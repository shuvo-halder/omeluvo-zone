package httpapi

// Audit #79 regressions: claimed webhook delivery (no double send
// when first attempt races the retry tick) and SSRF port/local-IP/
// panel-host rules.

import (
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func TestWebhookDeliveryClaimPreventsDoubleSend(t *testing.T) {
	srv, st, h := developerServer(t)
	_, userID := registerUser(t, h, "race@example.com")
	var hits atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(50 * time.Millisecond) // widen the race window
		w.WriteHeader(http.StatusOK)
	}))
	defer endpoint.Close()
	now := time.Now().UTC()
	wh := store.Webhook{ID: "wh-race", UserID: userID, URL: endpoint.URL,
		Events: []string{"app.created"}, Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := st.CreateWebhook(wh); err != nil {
		t.Fatal(err)
	}
	d := srv.queueDelivery(wh, "app.created", map[string]any{"app_id": "a1"})
	// First attempt + retry tick + duplicate goroutines, all at once.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			srv.deliverWebhook(d)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		srv.webhookRetryTick(time.Now().UTC())
	}()
	wg.Wait()
	// Retry tick spawns its own goroutine; give it a chance to (not) send.
	time.Sleep(150 * time.Millisecond)
	if got := hits.Load(); got != 1 {
		t.Fatalf("endpoint hits = %d, want exactly 1", got)
	}
	got := st.ListWebhookDeliveries(wh.ID, 1)[0]
	if got.Status != store.DeliveryDelivered || got.Attempts != 1 {
		t.Fatalf("delivery after race: %+v", got)
	}
}

func TestWebhookSSRFPortLocalAndPanelHost(t *testing.T) {
	oldLookup, oldIfaces := webhookLookupIP, interfaceIPs
	t.Cleanup(func() { webhookLookupIP, interfaceIPs = oldLookup, oldIfaces })
	// 45.33.32.156 is a public IP; pretend it is this host's own
	// interface address so only the local-interface rule rejects it.
	webhookLookupIP = func(host string) ([]net.IP, error) {
		switch host {
		case "hooks.example.com":
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		case "panel.example.com", "alias.example.com":
			return []net.IP{net.ParseIP("93.184.216.35")}, nil
		case "ownip.example.com":
			return []net.IP{net.ParseIP("45.33.32.156")}, nil
		}
		return nil, &net.DNSError{IsNotFound: true}
	}
	interfaceIPs = func() []net.IP { return []net.IP{net.ParseIP("45.33.32.156")} }

	// Port allowlist (https): 443/8443/default only.
	for _, u := range []string{
		"https://hooks.example.com:22/hook",
		"https://hooks.example.com:8080/hook",
		"https://hooks.example.com:9200/hook",
		"https://93.184.216.34:2375/hook",
	} {
		if _, msg := validateWebhookURL(u, false); msg == "" {
			t.Errorf("validateWebhookURL(%s) accepted, want port rejection", u)
		}
	}
	for _, u := range []string{
		"https://hooks.example.com/hook",
		"https://hooks.example.com:443/hook",
		"https://hooks.example.com:8443/hook",
	} {
		if _, msg := validateWebhookURL(u, false); msg != "" {
			t.Errorf("validateWebhookURL(%s) rejected: %s", u, msg)
		}
	}
	// Local interface IP rejected even though public, by name and literal.
	if _, msg := validateWebhookURL("https://ownip.example.com/hook", false); msg == "" {
		t.Error("webhook resolving to local interface IP accepted")
	}
	if _, msg := validateWebhookURL("https://45.33.32.156/hook", false); msg == "" {
		t.Error("webhook literal local interface IP accepted")
	}

	// Panel's own host rejected in production, by name and by alias IP.
	cfg := config.Config{AppEnv: "production", PanelPublicURL: "https://panel.example.com",
		APIPublicURL: "https://panel.example.com", SessionTTL: time.Hour}
	srv := New(cfg, store.NewMemoryStore(), log.New(io.Discard, "", 0))
	for _, u := range []string{
		"https://panel.example.com/hook",
		"https://alias.example.com/hook", // resolves to panel IP
	} {
		if _, msg := srv.validateWebhookTarget(u); msg == "" {
			t.Errorf("validateWebhookTarget(%s) accepted panel target", u)
		}
	}
	if _, msg := srv.validateWebhookTarget("https://hooks.example.com/hook"); msg != "" {
		t.Errorf("validateWebhookTarget external rejected: %s", msg)
	}
}
