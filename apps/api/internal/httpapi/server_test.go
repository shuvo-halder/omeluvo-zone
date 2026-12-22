package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func testServer(t *testing.T) http.Handler {
	t.Helper()
	cfg := config.Config{
		Port:           "8080",
		WebOrigin:      "http://localhost:3000",
		SessionTTL:     time.Hour,
		JoinTokenTTL:   30 * time.Minute,
		PanelPublicURL: "http://localhost:8080",
	}
	return New(cfg, store.NewMemoryStore(), log.New(io.Discard, "", 0)).Handler()
}

func doJSON(t *testing.T, h http.Handler, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: invalid JSON %q: %v", method, path, rec.Body.String(), err)
		}
	}
	return rec.Code, out
}

func TestRegisterJoinAgentFlowAndPlanLimit(t *testing.T) {
	h := testServer(t)

	code, body := doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": "User@Example.com", "password": "password123", "name": "Test User",
	})
	if code != http.StatusCreated {
		t.Fatalf("register: got %d (%v)", code, body)
	}
	token, _ := body["token"].(string)
	if token == "" {
		t.Fatal("register returned no token")
	}

	// Duplicate email -> 409 email_taken.
	code, body = doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": "user@example.com", "password": "password123", "name": "Dup",
	})
	if code != http.StatusConflict {
		t.Fatalf("duplicate register: got %d (%v)", code, body)
	}

	// Wrong password -> 401 invalid_credentials.
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "user@example.com", "password": "wrong-password",
	})
	if code != http.StatusUnauthorized {
		t.Fatalf("bad login: got %d", code)
	}

	// Join token + install command.
	code, body = doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps-1"})
	if code != http.StatusCreated {
		t.Fatalf("join-token: got %d (%v)", code, body)
	}
	joinToken, _ := body["join_token"].(string)
	install, _ := body["install_command"].(string)
	if joinToken == "" || !strings.Contains(install, "install-agent.sh") || !strings.Contains(install, joinToken) {
		t.Fatalf("bad install command: %q", install)
	}

	// Agent registers with the join token.
	code, body = doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
		"join_token": joinToken, "hostname": "vps1", "os": "linux", "arch": "amd64",
		"agent_version": "0.1.0",
		"capacity":      map[string]any{"cpu_cores": 2, "memory_mb": 4096, "disk_mb": 51200},
	})
	if code != http.StatusCreated {
		t.Fatalf("agent register: got %d (%v)", code, body)
	}
	agentToken, _ := body["agent_token"].(string)
	if agentToken == "" || body["node_id"] == "" {
		t.Fatalf("agent register missing fields: %v", body)
	}

	// Join token is single-use.
	code, _ = doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{"join_token": joinToken})
	if code != http.StatusUnauthorized {
		t.Fatalf("join token reuse: got %d, want 401", code)
	}

	// Heartbeat with agent token.
	code, body = doJSON(t, h, "POST", "/api/v1/agent/heartbeat", agentToken, map[string]any{
		"agent_version": "0.1.0",
		"capacity":      map[string]any{"cpu_cores": 2, "memory_mb": 4096, "disk_mb": 51200},
	})
	if code != http.StatusOK || body["ok"] != true {
		t.Fatalf("heartbeat: got %d (%v)", code, body)
	}

	// Free plan: 1 node used, so a second join token is refused.
	code, body = doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps-2"})
	if code != http.StatusForbidden {
		t.Fatalf("plan limit: got %d (%v), want 403", code, body)
	}

	// Nodes list shows the registered node online.
	code, body = doJSON(t, h, "GET", "/api/v1/nodes", token, nil)
	if code != http.StatusOK {
		t.Fatalf("nodes: got %d", code)
	}
	nodes, _ := body["nodes"].([]any)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 node, got %v", body["nodes"])
	}

	// Customer is not admin.
	code, _ = doJSON(t, h, "GET", "/api/v1/admin/overview", token, nil)
	if code != http.StatusForbidden {
		t.Fatalf("admin overview as customer: got %d, want 403", code)
	}

	// Logout revokes the session.
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/logout", token, nil)
	if code != http.StatusOK {
		t.Fatalf("logout: got %d", code)
	}
	code, _ = doJSON(t, h, "GET", "/api/v1/me", token, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("me after logout: got %d, want 401", code)
	}
}

func TestHealthAndPlans(t *testing.T) {
	h := testServer(t)
	code, body := doJSON(t, h, "GET", "/healthz", "", nil)
	if code != http.StatusOK || body["status"] != "ok" || body["service"] != "omeluvo-zone-api" {
		t.Fatalf("healthz: got %d (%v)", code, body)
	}
	code, body = doJSON(t, h, "GET", "/api/v1/plans", "", nil)
	plans, _ := body["plans"].([]any)
	if code != http.StatusOK || len(plans) != 3 {
		t.Fatalf("plans: got %d (%v)", code, body)
	}
}
