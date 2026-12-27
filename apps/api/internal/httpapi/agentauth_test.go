package httpapi

// Audit #8: forwarded client-cert binding behind Caddy (trusted-proxy
// only), spoofed headers from untrusted peers ignored, and owner
// agent-token rotation/revocation.

import (
	"bytes"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/omeluvo-zone/api/internal/config"
)

// agentAuthFixture registers a user + node on a server that trusts
// 172.28.0.2 (the prod Caddy) and issues agent certificates.
func agentAuthFixture(t *testing.T) (*Server, http.Handler, string, string, string) {
	t.Helper()
	certPEM, keyPEM := testCA(t)
	s, h := phase5Server(t, func(cfg *config.Config) {
		cfg.TrustedProxies = "172.28.0.2/32"
		cfg.AgentCACertPEM = certPEM
		cfg.AgentCAKeyPEM = keyPEM
	})
	userToken := registerPhase5(t, h, "agentauth@example.com")
	code, body := doJSON(t, h, "POST", "/api/v1/nodes/join-token", userToken, map[string]any{"name": "vps-1"})
	if code != http.StatusCreated {
		t.Fatalf("join token: %d %v", code, body)
	}
	code, body = doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
		"join_token": body["join_token"], "hostname": "vps1", "os": "ubuntu", "arch": "amd64",
		"agent_version": "test", "capacity": map[string]any{"cpu_cores": 2, "memory_mb": 4096, "disk_mb": 40960},
	})
	if code != http.StatusCreated {
		t.Fatalf("agent register: %d %v", code, body)
	}
	nodeID, _ := body["node_id"].(string)
	agentToken, _ := body["agent_token"].(string)
	if nodeID == "" || agentToken == "" {
		t.Fatalf("register missing node/token: %v", body)
	}
	return s, h, userToken, nodeID, agentToken
}

// heartbeatAs posts a heartbeat with explicit peer + cert headers.
func heartbeatAs(t *testing.T, h http.Handler, agentToken, remoteAddr, subject, serial string) int {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"agent_version": "test"})
	req := httptest.NewRequest("POST", "/api/v1/agent/heartbeat", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+agentToken)
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	if subject != "" {
		req.Header.Set(headerClientCertSubject, subject)
	}
	if serial != "" {
		req.Header.Set(headerClientCertSerial, serial)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestForwardedCertBindingFromTrustedProxy(t *testing.T) {
	s, h, _, nodeID, agentToken := agentAuthFixture(t)
	node, ok := s.store.NodeByID(nodeID)
	if !ok || node.CertSerial == "" {
		t.Fatalf("node has no recorded cert serial: %+v", node)
	}
	serialInt, _ := new(big.Int).SetString(node.CertSerial, 16)
	decimalSerial := serialInt.String() // Caddy forwards decimal
	trusted := "172.28.0.2:443"

	// Matching forwarded identity (CN + decimal serial) is accepted.
	if code := heartbeatAs(t, h, agentToken, trusted,
		"CN="+nodeID+",O=Omeluvo Zone agent", decimalSerial); code != http.StatusOK {
		t.Fatalf("matching forwarded cert: got %d, want 200", code)
	}
	// Hex serial + bare CN subject also accepted.
	if code := heartbeatAs(t, h, agentToken, trusted, nodeID, node.CertSerial); code != http.StatusOK {
		t.Fatalf("hex serial forwarded cert: got %d, want 200", code)
	}
	// Another node's certificate with this node's token: rejected.
	if code := heartbeatAs(t, h, agentToken, trusted,
		"CN=some-other-node,O=Omeluvo Zone agent", decimalSerial); code != http.StatusUnauthorized {
		t.Fatalf("cert CN mismatch: got %d, want 401", code)
	}
	// Right CN, wrong serial (e.g. superseded/foreign cert): rejected.
	if code := heartbeatAs(t, h, agentToken, trusted,
		"CN="+nodeID, "12345"); code != http.StatusUnauthorized {
		t.Fatalf("cert serial mismatch: got %d, want 401", code)
	}
	// #63: cert-issued node, no certificate forwarded: token-only rejected.
	if code := heartbeatAs(t, h, agentToken, trusted, "", ""); code != http.StatusUnauthorized {
		t.Fatalf("token-only cert-issued node: got %d, want 401", code)
	}
}

func TestSpoofedCertHeadersFromUntrustedPeerIgnored(t *testing.T) {
	_, h, _, nodeID, agentToken := agentAuthFixture(t)
	// Direct (untrusted) peer spoofing a cert identity: headers are
	// stripped/ignored, leaving token-only — rejected for a cert-issued
	// node (#63), so spoofing cannot impersonate it.
	if code := heartbeatAs(t, h, agentToken, "203.0.113.9:5555",
		"CN=some-other-node", "999"); code != http.StatusUnauthorized {
		t.Fatalf("spoofed headers from untrusted peer: got %d, want 401", code)
	}
	// Spoofed matching identity cannot rescue a bad token.
	if code := heartbeatAs(t, h, "bogus-token", "203.0.113.9:5555",
		"CN="+nodeID, "1"); code != http.StatusUnauthorized {
		t.Fatalf("bad token + spoofed cert: got %d, want 401", code)
	}
	// Default httptest peer is untrusted too.
	if code := heartbeatAs(t, h, agentToken, "", "CN=some-other-node", "999"); code != http.StatusUnauthorized {
		t.Fatalf("spoofed headers default peer: got %d, want 401", code)
	}
}

func TestAgentTokenRotateAndRevoke(t *testing.T) {
	s, h, userToken, nodeID, agentToken := agentAuthFixture(t)

	// Another user cannot rotate/revoke (404, no probing).
	otherToken := registerPhase5(t, h, "other@example.com")
	if code, _ := doJSON(t, h, "POST", "/api/v1/nodes/"+nodeID+"/agent-token/rotate", otherToken, nil); code != http.StatusNotFound {
		t.Fatalf("rotate as non-owner: got %d, want 404", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/nodes/"+nodeID+"/agent-token/revoke", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("revoke unauthenticated: got %d, want 401", code)
	}

	// Rotate: new token shown once, old token dead immediately.
	code, body := doJSON(t, h, "POST", "/api/v1/nodes/"+nodeID+"/agent-token/rotate", userToken, nil)
	if code != http.StatusOK {
		t.Fatalf("rotate: %d %v", code, body)
	}
	newToken, _ := body["agent_token"].(string)
	if newToken == "" || newToken == agentToken {
		t.Fatalf("rotate returned bad token: %v", body)
	}
	if code := heartbeatAs(t, h, agentToken, "", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("old token after rotate: got %d, want 401", code)
	}
	node, _ := s.store.NodeByID(nodeID)
	if code := heartbeatAs(t, h, newToken, "172.28.0.2:443", "CN="+nodeID, node.CertSerial); code != http.StatusOK {
		t.Fatalf("new token + cert after rotate: got %d, want 200", code)
	}
	if code := heartbeatAs(t, h, newToken, "", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("new token token-only: got %d, want 401 (#63)", code)
	}
	// Cert rotation endpoint also rejects the old token.
	if code, _ := doJSON(t, h, "POST", "/api/v1/agent/cert/rotate", agentToken, nil); code != http.StatusUnauthorized {
		t.Fatalf("cert rotate with old token: got %d, want 401", code)
	}

	// Revoke: agent auth blocked, node flagged revoked in the list.
	code, body = doJSON(t, h, "POST", "/api/v1/nodes/"+nodeID+"/agent-token/revoke", userToken, nil)
	if code != http.StatusOK || body["revoked"] != true {
		t.Fatalf("revoke: %d %v", code, body)
	}
	if code := heartbeatAs(t, h, newToken, "", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("token after revoke: got %d, want 401", code)
	}
	if node, ok := s.store.NodeByID(nodeID); !ok || node.AgentTokenHash != "" || node.Status != "offline" {
		t.Fatalf("revoked node state: %+v", node)
	}
	code, body = doJSON(t, h, "GET", "/api/v1/nodes", userToken, nil)
	nodes, _ := body["nodes"].([]any)
	if code != http.StatusOK || len(nodes) != 1 ||
		nodes[0].(map[string]any)["agent_token_revoked"] != true {
		t.Fatalf("nodes list after revoke: %d %v", code, body)
	}

	// Rotating a revoked node un-revokes it with a fresh token.
	code, body = doJSON(t, h, "POST", "/api/v1/vps/"+nodeID+"/agent-token/rotate", userToken, nil)
	if code != http.StatusOK {
		t.Fatalf("rotate after revoke (vps alias): %d %v", code, body)
	}
	revived, _ := body["agent_token"].(string)
	node, _ = s.store.NodeByID(nodeID)
	if code := heartbeatAs(t, h, revived, "172.28.0.2:443", "CN="+nodeID, node.CertSerial); code != http.StatusOK {
		t.Fatalf("revived token + cert: got %d, want 200", code)
	}

	// Audit trail carries both actions.
	actions := map[string]bool{}
	for _, e := range s.store.AuditEntries() {
		actions[e.Action] = true
	}
	if !actions["agent.token_rotated"] || !actions["agent.token_revoked"] {
		t.Fatalf("audit missing token actions: %v", actions)
	}
}

func TestCNFromSubjectAndSerialMatches(t *testing.T) {
	cases := map[string]string{
		"CN=abc,O=Omeluvo Zone agent": "abc",
		"O=Omeluvo Zone agent,CN=abc": "abc",
		"abc":                         "abc",
		"O=only-org":                  "",
		"":                            "",
	}
	for in, want := range cases {
		if got := cnFromSubject(in); got != want {
			t.Errorf("cnFromSubject(%q) = %q, want %q", in, got, want)
		}
	}
	if !serialMatches("255", "ff") || !serialMatches("ff", "ff") || !serialMatches("FF", "ff") {
		t.Error("serialMatches should accept decimal and hex")
	}
	if serialMatches("254", "ff") || serialMatches("zz", "ff") || serialMatches("", "ff") {
		t.Error("serialMatches should reject wrong/unparseable serials")
	}
}
