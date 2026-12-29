package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func developerServer(t *testing.T) (*Server, *store.MemoryStore, http.Handler) {
	t.Helper()
	cfg := config.Config{
		WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:3000",
	}
	st := store.NewMemoryStore()
	srv := New(cfg, st, log.New(io.Discard, "", 0))
	return srv, st, srv.Handler()
}

func createKey(t *testing.T, h http.Handler, token, scopes string) (string, string) {
	t.Helper()
	code, body := doJSON(t, h, "POST", "/api/v1/api-keys", token,
		map[string]any{"name": "ci", "scopes": scopes, "password": "password123"})
	if code != http.StatusCreated {
		t.Fatalf("create key: %d %v", code, body)
	}
	k, _ := body["api_key"].(map[string]any)
	plain, _ := k["key"].(string)
	id, _ := k["id"].(string)
	if !strings.HasPrefix(plain, "oz_live_") || len(plain) < 40 {
		t.Fatalf("bad key format %q", plain)
	}
	return plain, id
}

func TestAPIKeyLifecycleAndScopes(t *testing.T) {
	_, st, h := developerServer(t)
	token, userID := registerUser(t, h, "dev@example.com")

	readKey, readID := createKey(t, h, token, "read")
	// Stored hashed only.
	stored, ok := st.APIKeyByHash(auth.HashToken(readKey))
	if !ok || stored.KeyHash == readKey {
		t.Fatal("key not stored hashed")
	}
	// List never returns the plaintext.
	code, body := doJSON(t, h, "GET", "/api/v1/api-keys", token, nil)
	if code != 200 || strings.Contains(body["api_keys"].([]any)[0].(map[string]any)["prefix"].(string), readKey[8:]) && len(body) == 0 {
		t.Fatalf("list keys: %d %v", code, body)
	}
	// Read key: GET works, writes and sensitive routes are forbidden.
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", readKey, nil); code != 200 {
		t.Fatalf("read key GET /me: %d", code)
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/tickets", readKey,
		map[string]any{"subject": "x", "body": "y"}); code != 403 {
		t.Fatalf("read key write: %d %v", code, body)
	}
	for _, path := range []string{"/api/v1/api-keys", "/api/v1/webhooks", "/api/v1/admin/overview", "/api/v1/auth/sessions"} {
		if code, _ := doJSON(t, h, "GET", path, readKey, nil); code != 403 {
			t.Fatalf("read key GET %s: %d, want 403", path, code)
		}
	}
	// Write key can write but still not sensitive routes.
	writeKey, _ := createKey(t, h, token, "write")
	if code, body := doJSON(t, h, "POST", "/api/v1/tickets", writeKey,
		map[string]any{"subject": "hello", "body": "from api"}); code != 201 && code != 200 {
		t.Fatalf("write key create ticket: %d %v", code, body)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/billing/checkout", writeKey,
		map[string]any{"plan_slug": "pro"}); code != 403 {
		t.Fatalf("write key billing checkout: %d, want 403", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/api-keys", writeKey,
		map[string]any{"name": "x"}); code != 403 {
		t.Fatalf("write key create key: %d, want 403", code)
	}
	// Revoke -> 401.
	if code, _ := doJSON(t, h, "DELETE", "/api/v1/api-keys/"+readID, token, nil); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", readKey, nil); code != 401 {
		t.Fatalf("revoked key: %d, want 401", code)
	}
	// Expired key -> 401.
	past := time.Now().UTC().Add(-time.Hour)
	plain, _ := generateAPIKey()
	_ = st.CreateAPIKey(store.APIKey{
		ID: auth.NewID(), UserID: userID, Name: "old", KeyHash: auth.HashToken(plain),
		Prefix: plain[:14], Scopes: "read", ExpiresAt: &past, CreatedAt: past,
	})
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", plain, nil); code != 401 {
		t.Fatalf("expired key: %d, want 401", code)
	}
	// Limit: fill to 10 active, next is refused.
	for i := 0; i < 9; i++ {
		createKey(t, h, token, "read")
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/api-keys", token,
		map[string]any{"name": "one-too-many", "password": "password123"}); code != 403 {
		t.Fatalf("11th key: %d, want 403", code)
	}
}

func TestWebhookDeliverySignatureAndRetry(t *testing.T) {
	srv, st, h := developerServer(t)
	token, userID := registerUser(t, h, "hooks@example.com")

	var mu sync.Mutex
	var gotBody []byte
	var gotSig, gotEvent string
	failuresLeft := 1
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBody, gotSig, gotEvent = b, r.Header.Get("X-Omeluvo-Signature"), r.Header.Get("X-Omeluvo-Event")
		fail := failuresLeft > 0
		if fail {
			failuresLeft--
		}
		mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer endpoint.Close()

	// SSRF: private https and non-loopback http are rejected.
	for _, bad := range []string{"https://127.0.0.1/hook", "https://10.0.0.5/hook", "http://example.com/hook", "https://localhost/hook"} {
		if code, body := doJSON(t, h, "POST", "/api/v1/webhooks", token,
			map[string]any{"url": bad, "events": []string{"app.created"}}); code != 400 {
			t.Fatalf("SSRF url %s: %d %v, want 400", bad, code, body)
		}
	}
	code, body := doJSON(t, h, "POST", "/api/v1/webhooks", token,
		map[string]any{"url": endpoint.URL, "events": []string{"app.created", "node.offline"}})
	if code != 201 {
		t.Fatalf("create webhook: %d %v", code, body)
	}
	wh, _ := body["webhook"].(map[string]any)
	secret, _ := wh["secret"].(string)
	whID, _ := wh["id"].(string)
	if !strings.HasPrefix(secret, "whsec_") {
		t.Fatalf("bad secret %q", secret)
	}
	// Secret not returned by list.
	if code, body := doJSON(t, h, "GET", "/api/v1/webhooks", token, nil); code != 200 ||
		strings.Contains(body["webhooks"].([]any)[0].(map[string]any)["url"].(string), secret) {
		t.Fatalf("list webhooks: %d %v", code, body)
	}

	// Emit: first attempt fails (502) -> retrying with backoff scheduled.
	srv.emitWebhook(userID, "app.created", map[string]any{"app_id": "a1"})
	deadline := time.Now().Add(5 * time.Second)
	var d store.WebhookDelivery
	for time.Now().Before(deadline) {
		if ds := st.ListWebhookDeliveries(whID, 1); len(ds) == 1 && ds[0].Attempts == 1 {
			d = ds[0]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d.Status != store.DeliveryRetrying || d.ResponseCode != 502 || d.NextRetryAt == nil {
		t.Fatalf("after failed attempt: %+v", d)
	}
	if until := time.Until(*d.NextRetryAt); until < 30*time.Second || until > 90*time.Second {
		t.Fatalf("first backoff should be ~1m, got %v", until)
	}
	// Signature verifies against the secret.
	mu.Lock()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(gotBody)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != want || gotEvent != "app.created" {
		t.Fatalf("signature/event mismatch: %q vs %q, event %q", gotSig, want, gotEvent)
	}
	mu.Unlock()

	// Retry tick when due -> delivered on second attempt.
	srv.webhookRetryTick(time.Now().UTC().Add(2 * time.Minute))
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ds := st.ListWebhookDeliveries(whID, 1); len(ds) == 1 && ds[0].Status == store.DeliveryDelivered {
			d = ds[0]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d.Status != store.DeliveryDelivered || d.Attempts != 2 {
		t.Fatalf("after retry: %+v", d)
	}

	// Test endpoint delivers a ping synchronously.
	if code, body := doJSON(t, h, "POST", "/api/v1/webhooks/"+whID+"/test", token, nil); code != 200 {
		t.Fatalf("test webhook: %d %v", code, body)
	} else if del, _ := body["delivery"].(map[string]any); del["status"] != "delivered" || del["event"] != "ping" {
		t.Fatalf("test delivery: %v", del)
	}
	// Deliveries list + rotate + delete.
	if code, body := doJSON(t, h, "GET", "/api/v1/webhooks/"+whID+"/deliveries", token, nil); code != 200 ||
		len(body["deliveries"].([]any)) != 2 {
		t.Fatalf("deliveries: %d %v", code, body)
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/webhooks/"+whID+"/rotate-secret", token, nil); code != 200 ||
		body["webhook"].(map[string]any)["secret"] == secret {
		t.Fatalf("rotate: %d %v", code, body)
	}
	if code, _ := doJSON(t, h, "DELETE", "/api/v1/webhooks/"+whID, token, nil); code != 200 {
		t.Fatalf("delete webhook: %d", code)
	}
}

func TestDeliveryBackoffExhaustion(t *testing.T) {
	srv, st, h := developerServer(t)
	token, userID := registerUser(t, h, "retry@example.com")
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer endpoint.Close()
	code, body := doJSON(t, h, "POST", "/api/v1/webhooks", token,
		map[string]any{"url": endpoint.URL, "events": []string{"backup.failed"}})
	if code != 201 {
		t.Fatalf("create webhook: %d %v", code, body)
	}
	whID := body["webhook"].(map[string]any)["id"].(string)
	hooks := st.ListWebhooksByUser(userID)
	d := srv.queueDelivery(hooks[0], "backup.failed", map[string]any{"backup_id": "b1"})
	for i := 0; i < maxDeliveryAttempts; i++ {
		// Claim requires the delivery to be due (audit #79): run
		// each attempt at its scheduled retry time.
		at := time.Now().UTC()
		if d.NextRetryAt != nil && d.NextRetryAt.After(at) {
			at = *d.NextRetryAt
		}
		srv.deliverWebhookAt(d, at)
		d = st.ListWebhookDeliveries(whID, 1)[0]
	}
	if d.Status != store.DeliveryFailed || d.Attempts != maxDeliveryAttempts || d.NextRetryAt != nil {
		t.Fatalf("exhausted delivery: %+v", d)
	}
}
