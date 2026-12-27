package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/store"
)

func TestAgentUpdateAvailableCompare(t *testing.T) {
	cases := []struct {
		current, latest string
		want            bool
	}{
		{"v0.6.0", "v0.7.0", true},
		{"0.6.0-dev", "v0.6.0", false},
		{"v0.7.0", "v0.7.0", false},
		{"v0.8.0", "v0.7.0", false},
		{"v0.6.0", "", false},
		{"", "v0.7.0", true},
	}
	for _, c := range cases {
		if got := agentUpdateAvailable(c.current, c.latest); got != c.want {
			t.Errorf("agentUpdateAvailable(%q,%q)=%v want %v", c.current, c.latest, got, c.want)
		}
	}
}

func TestAgentUpdateEndpointGatesAndDispatch(t *testing.T) {
	f := newTeamFixture(t)
	_ = f.st.UpdateUserPlan(f.ownerID, "team")
	ownerToken := login(t, f.h, "owner@example.com")
	memberToken, _ := f.inviteAndAccept(t, ownerToken, "umember@example.com", "member")
	adminToken, _ := f.inviteAndAccept(t, ownerToken, "uadmin@example.com", "admin")
	_ = f.st.UpdateNodeHeartbeat(f.nodeID, "v0.6.0", store.Capacity{}, time.Now().UTC())

	// Fake release server: sha256sums.txt for the derived download URL.
	wantSHA := strings.Repeat("a", 64)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/sha256sums.txt") {
			fmt.Fprintf(w, "%s  zone-agent-linux-amd64\n%s  zone-agent-linux-arm64\n",
				wantSHA, strings.Repeat("b", 64))
			return
		}
		http.NotFound(w, r)
	}))
	defer release.Close()
	f.srv.cfg.AgentLatestVersion = "v0.7.0"
	f.srv.cfg.AgentReleaseBaseURL = release.URL

	base := "/api/v1/vps/" + f.nodeID + "/agent-update"

	// Member cannot trigger; anonymous cannot either.
	if code, _ := doJSON(t, f.h, "POST", base, memberToken, map[string]any{}); code != 403 {
		t.Fatalf("member update: %d, want 403", code)
	}
	if code, _ := doJSON(t, f.h, "POST", base, "", map[string]any{}); code != 401 {
		t.Fatalf("anon update: %d, want 401", code)
	}
	// Owner, but agent offline -> 503.
	if code, body := doJSON(t, f.h, "POST", base, ownerToken, map[string]any{}); code != 503 {
		t.Fatalf("offline update: %d %v, want 503", code, body)
	}
	// Bad version / plain-http URL -> 400.
	if code, _ := doJSON(t, f.h, "POST", base, ownerToken,
		map[string]any{"version": "latest; rm -rf"}); code != 400 {
		t.Fatalf("bad version: %d, want 400", code)
	}
	// #56: owner/team-admin custom URL or sha256 is forbidden outright
	// (arbitrary root binary); only platform admins may pass them.
	if code, _ := doJSON(t, f.h, "POST", base, ownerToken,
		map[string]any{"download_url": "https://example.com/zone-agent", "sha256": wantSHA}); code != 403 {
		t.Fatalf("owner custom url: %d, want 403", code)
	}
	if code, _ := doJSON(t, f.h, "POST", base, adminToken,
		map[string]any{"sha256": wantSHA}); code != 403 {
		t.Fatalf("team-admin custom sha: %d, want 403", code)
	}

	// Fake agent online; capture the command.
	ts := httptest.NewServer(f.h)
	defer ts.Close()
	code, body := doJSON(t, f.h, "POST", "/api/v1/vps/"+f.nodeID+"/agent-token/rotate", ownerToken, nil)
	if code != 200 {
		t.Fatalf("rotate: %d %v", code, body)
	}
	agentToken, _ := body["agent_token"].(string)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"
	agentWS, _, err := websocket.DefaultDialer.Dial(wsURL,
		http.Header{"Authorization": {"Bearer " + agentToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer agentWS.Close()
	var mu sync.Mutex
	var cmds []AgentCommand
	go func() {
		for {
			var cmd AgentCommand
			if err := agentWS.ReadJSON(&cmd); err != nil {
				return
			}
			if cmd.Action != "agent_update" {
				continue // proxy_sync on connect etc.
			}
			mu.Lock()
			cmds = append(cmds, cmd)
			mu.Unlock()
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !f.srv.hub.AgentOnline(f.nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	// Team admin triggers with defaults: version + URL derived,
	// checksum fetched from sha256sums.txt.
	code, body = doJSON(t, f.h, "POST", base, adminToken, map[string]any{})
	if code != 202 {
		t.Fatalf("admin update: %d %v, want 202", code, body)
	}
	if body["version"] != "v0.7.0" {
		t.Fatalf("version = %v", body["version"])
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := len(cmds)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(cmds) != 1 || cmds[0].Action != "agent_update" {
		t.Fatalf("commands = %+v", cmds)
	}
	var payload map[string]any
	if err := json.Unmarshal(cmds[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["sha256"] != wantSHA {
		t.Fatalf("payload sha256 = %v, want fetched %s", payload["sha256"], wantSHA)
	}
	if url, _ := payload["download_url"].(string); !strings.HasSuffix(url, "/v0.7.0/zone-agent-linux-amd64") {
		t.Fatalf("payload download_url = %v", payload["download_url"])
	}

	// Node list advertises the update.
	code, body = doJSON(t, f.h, "GET", "/api/v1/vps", ownerToken, nil)
	if code != 200 {
		t.Fatalf("list vps: %d", code)
	}
	nodes, _ := body["vps"].([]any)
	if len(nodes) != 1 {
		t.Fatalf("nodes = %v", body)
	}
	node, _ := nodes[0].(map[string]any)
	if node["agent_update_available"] != true || node["latest_agent_version"] != "v0.7.0" {
		t.Fatalf("node update fields = %v / %v", node["agent_update_available"], node["latest_agent_version"])
	}

	// Platform-admin endpoint: non-admin refused, unknown node 404.
	if code, _ := doJSON(t, f.h, "POST", "/api/v1/admin/nodes/"+f.nodeID+"/agent-update",
		ownerToken, map[string]any{}); code != 403 {
		t.Fatalf("non-admin platform update: %d, want 403", code)
	}
}

func TestFetchReleaseChecksumMissing(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, err := fetchReleaseChecksum(context.Background(),
		srv.URL+"/v9.9.9/sha256sums.txt", "zone-agent-linux-amd64", true); err == nil {
		t.Fatal("expected error for unpublished release")
	}
	// #56 SSRF: loopback/private checksum URLs refused when loopback
	// is not allowed (production), http refused even for public hosts.
	for _, u := range []string{
		srv.URL + "/sha256sums.txt",
		"https://127.0.0.1/sha256sums.txt",
		"https://10.0.0.5/sha256sums.txt",
		"http://example.com/sha256sums.txt",
	} {
		if _, err := fetchReleaseChecksum(context.Background(), u, "zone-agent-linux-amd64", false); err == nil {
			t.Fatalf("checksum fetch %s allowed, want SSRF refusal", u)
		}
	}
}
