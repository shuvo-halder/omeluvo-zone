package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAdminGatewaysSettings(t *testing.T) {
	_, st, h := phase4Server(t)
	userToken, _ := registerUser(t, h, "gw-user@example.com")
	if code, _ := doJSON(t, h, "GET", "/api/v1/admin/gateways", userToken, nil); code != 403 {
		t.Fatalf("non-admin gateways: %d, want 403", code)
	}
	makeAdmin(t, st, "gw-boss@example.com")
	adminTok := login(t, h, "gw-boss@example.com")

	code, body := doJSON(t, h, "PUT", "/api/v1/admin/gateways", adminTok, map[string]any{
		"fields": map[string]any{
			"stripe_secret_key":     "sk_test_secret123",
			"stripe_webhook_secret": "whsec_secret123",
			"bkash_username":        "merchant1",
			"paddle_env":            "production",
		},
	})
	if code != 200 {
		t.Fatalf("PUT gateways: %d %v", code, body)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "sk_test_secret123") || strings.Contains(string(raw), "whsec_secret123") {
		t.Fatalf("secret leaked in view: %s", raw)
	}
	if !strings.Contains(string(raw), `"stripe_secret_key_set":true`) ||
		!strings.Contains(string(raw), `"bkash_username":"merchant1"`) {
		t.Fatalf("view missing set/value: %s", raw)
	}
	// Stored secret must be encrypted, not plaintext.
	stored, _ := st.GetSetting(gatewaysSettingKey)
	if strings.Contains(stored, "sk_test_secret123") {
		t.Fatal("secret stored in plaintext")
	}
	// Blank secret keeps saved; unknown field rejected; bad paddle env rejected.
	code, _ = doJSON(t, h, "PUT", "/api/v1/admin/gateways", adminTok, map[string]any{
		"fields": map[string]any{"stripe_secret_key": ""},
	})
	if code != 200 {
		t.Fatalf("blank-secret PUT: %d", code)
	}
	if code, _ := doJSON(t, h, "PUT", "/api/v1/admin/gateways", adminTok, map[string]any{
		"fields": map[string]any{"nope": "x"},
	}); code != 400 {
		t.Fatalf("unknown field: %d, want 400", code)
	}
	if code, _ := doJSON(t, h, "PUT", "/api/v1/admin/gateways", adminTok, map[string]any{
		"fields": map[string]any{"paddle_env": "prod"},
	}); code != 400 {
		t.Fatalf("bad paddle_env: %d, want 400", code)
	}
	// Billing view reflects DB-configured stripe.
	code, body = doJSON(t, h, "GET", "/api/v1/billing", userToken, nil)
	raw, _ = json.Marshal(body)
	if code != 200 || !strings.Contains(string(raw), `"name":"stripe"`) {
		t.Fatalf("billing gateways: %d %s", code, raw)
	}
	// Clear removes panel settings.
	code, body = doJSON(t, h, "DELETE", "/api/v1/admin/gateways", adminTok, nil)
	raw, _ = json.Marshal(body)
	if code != 200 || body["has_panel"] != false || strings.Contains(string(raw), `"bkash_username":"merchant1"`) {
		t.Fatalf("after clear: %d %s", code, raw)
	}
}

// #80: gateway base URLs must be https (http only for loopback dev),
// since gateway credentials are sent to them.
func TestAdminGatewaysBaseURLHTTPSOnly(t *testing.T) {
	_, st, h := phase4Server(t)
	makeAdmin(t, st, "gw-https@example.com")
	adminTok := login(t, h, "gw-https@example.com")
	for _, tc := range []struct {
		url  string
		want int
	}{
		{"http://evil.example.com", 400},
		{"http://192.168.1.10:8080", 400},
		{"ftp://example.com", 400},
		{"https://user:pass@example.com", 400},
		{"https://api.example.com?x=1", 400},
		{"https://tokenized.pay.bka.sh/v1.2.0-beta", 200},
		{"http://localhost:9999", 200},
		{"http://127.0.0.1:9999", 200},
		{"http://[::1]:9999", 200},
	} {
		code, body := doJSON(t, h, "PUT", "/api/v1/admin/gateways", adminTok, map[string]any{
			"fields": map[string]any{"bkash_base_url": tc.url},
		})
		if code != tc.want {
			t.Fatalf("bkash_base_url %q: %d want %d (%v)", tc.url, code, tc.want, body)
		}
	}
}
