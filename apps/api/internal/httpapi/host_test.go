package httpapi

// Host tools API (audit #12): opt-in gate, owner/admin-only (member and
// viewer refused), deny-rule refusal, audit entries, fake-agent round
// trips for exec/firewall/SSH keys.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestHostToolsGatesAndFakeAgent(t *testing.T) {
	f := newTeamFixture(t)
	_ = f.st.UpdateUserPlan(f.ownerID, "team")
	ownerToken := login(t, f.h, "owner@example.com")
	memberToken, _ := f.inviteAndAccept(t, ownerToken, "hmember@example.com", "member")
	adminToken, _ := f.inviteAndAccept(t, ownerToken, "hadmin@example.com", "admin")
	viewerToken, _ := f.inviteAndAccept(t, ownerToken, "hviewer@example.com", "viewer")

	// Fake agent on the real WS channel.
	ts := httptest.NewServer(f.h)
	defer ts.Close()
	// Give the node a known agent token hash via rotation endpoint.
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
	var actions []string
	go func() {
		for {
			var cmd AgentCommand
			if err := agentWS.ReadJSON(&cmd); err != nil {
				return
			}
			mu.Lock()
			actions = append(actions, cmd.Action)
			mu.Unlock()
			okTrue := true
			msg := AgentMessage{Type: "event", Event: "command_result",
				CommandID: cmd.CommandID, OK: &okTrue}
			switch cmd.Action {
			case "host_exec":
				msg.Data = json.RawMessage(`{"output":"uid=0(root)\n","exit_code":0,"pty":false}`)
			case "host_firewall_list", "host_firewall_add", "host_firewall_remove":
				msg.Data = json.RawMessage(`{"backend":"ufw","ssh_port":22,"rules":["22/tcp ALLOW IN Anywhere"]}`)
			case "host_ssh_keys_list":
				msg.Data = json.RawMessage(`{"keys":[{"type":"ssh-ed25519","fingerprint":"SHA256:abc","comment":"laptop"}]}`)
			case "host_ssh_key_add":
				msg.Data = json.RawMessage(`{"key":{"type":"ssh-ed25519","fingerprint":"SHA256:abc","comment":"laptop"}}`)
			default:
				msg.Data = json.RawMessage(`{"ok":true}`)
			}
			_ = agentWS.WriteJSON(msg)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !f.srv.hub.AgentOnline(f.nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !f.srv.hub.AgentOnline(f.nodeID) {
		t.Fatal("fake agent never online")
	}
	base := "/api/v1/vps/" + f.nodeID + "/host"

	// Opt-in off: even the owner is refused, with the specific code.
	code, body = doJSON(t, f.h, "POST", base+"/exec", ownerToken, map[string]any{"command": "id"})
	if code != http.StatusForbidden {
		t.Fatalf("exec while disabled: %d %v", code, body)
	}
	if e, _ := body["error"].(map[string]any); e["code"] != "host_tools_disabled" {
		t.Fatalf("disabled code: %v", body)
	}
	// Toggle is owner-only: admin gets 404, owner succeeds.
	code, _ = doJSON(t, f.h, "PUT", base, adminToken, map[string]any{"enabled": true})
	if code != http.StatusNotFound {
		t.Fatalf("admin toggle: %d", code)
	}
	code, body = doJSON(t, f.h, "PUT", base, ownerToken, map[string]any{"enabled": true})
	if code != 200 || body["host_tools_enabled"] != true {
		t.Fatalf("owner toggle: %d %v", code, body)
	}

	// Member/viewer refused on every host action.
	for _, token := range []string{memberToken, viewerToken} {
		for _, tc := range []struct {
			method, path string
			body         any
		}{
			{"POST", base + "/exec", map[string]any{"command": "id"}},
			{"GET", base + "/firewall", nil},
			{"POST", base + "/firewall/rules", map[string]any{"port": 9000}},
			{"GET", base + "/ssh-keys", nil},
			{"POST", base + "/ssh-keys", map[string]any{"public_key": "ssh-ed25519 AAAA x"}},
		} {
			code, _ = doJSON(t, f.h, tc.method, tc.path, token, tc.body)
			if code != http.StatusForbidden {
				t.Fatalf("%s %s as member/viewer: %d", tc.method, tc.path, code)
			}
		}
	}

	// Owner + admin exec works, labelled non-PTY.
	for _, token := range []string{ownerToken, adminToken} {
		code, body = doJSON(t, f.h, "POST", base+"/exec", token, map[string]any{"command": "id"})
		if code != 200 || body["pty"] != false || !strings.Contains(body["output"].(string), "uid=0") {
			t.Fatalf("exec: %d %v", code, body)
		}
		if mode, _ := body["mode"].(string); !strings.Contains(mode, "non-PTY") {
			t.Fatalf("exec mode label: %v", body)
		}
	}
	// Firewall: deny refused at the API before the agent sees it.
	mu.Lock()
	before := len(actions)
	mu.Unlock()
	code, _ = doJSON(t, f.h, "POST", base+"/firewall/rules", ownerToken,
		map[string]any{"port": 22, "action": "deny"})
	if code != http.StatusBadRequest {
		t.Fatalf("deny rule: %d", code)
	}
	mu.Lock()
	if len(actions) != before {
		t.Fatalf("deny rule reached agent: %v", actions)
	}
	mu.Unlock()
	code, body = doJSON(t, f.h, "POST", base+"/firewall/rules", adminToken,
		map[string]any{"port": 9000, "proto": "tcp", "source": "203.0.113.0/24"})
	if code != 200 || body["backend"] != "ufw" {
		t.Fatalf("firewall add: %d %v", code, body)
	}
	code, body = doJSON(t, f.h, "GET", base+"/ssh-keys", ownerToken, nil)
	if code != 200 || len(body["keys"].([]any)) != 1 {
		t.Fatalf("ssh keys list: %d %v", code, body)
	}
	// Private key paste refused at the API.
	code, _ = doJSON(t, f.h, "POST", base+"/ssh-keys", ownerToken,
		map[string]any{"public_key": "-----BEGIN OPENSSH PRIVATE KEY----- xyz"})
	if code != http.StatusBadRequest {
		t.Fatalf("private key add: %d", code)
	}

	// Audit trail contains toggle + exec + firewall + ssh actions.
	seen := map[string]bool{}
	for _, e := range f.st.AuditEntries() {
		seen[e.Action] = true
		if e.Action == "host.exec" && !strings.Contains(e.Detail, "$ id") {
			t.Fatalf("exec audit detail: %q", e.Detail)
		}
	}
	for _, want := range []string{"host.tools_toggle", "host.exec", "host.firewall_allow_add"} {
		if !seen[want] {
			t.Fatalf("missing audit %s (have %v)", want, seen)
		}
	}

	// Disabling again blocks admin too.
	code, _ = doJSON(t, f.h, "PUT", base, ownerToken, map[string]any{"enabled": false})
	if code != 200 {
		t.Fatalf("disable: %d", code)
	}
	code, _ = doJSON(t, f.h, "POST", base+"/exec", adminToken, map[string]any{"command": "id"})
	if code != http.StatusForbidden {
		t.Fatalf("admin exec after disable: %d", code)
	}
}

// VPS console (host PTY): ticket gates mirror host tools, and a browser
// socket round-trips through a fake agent (start/input/data/close).
func TestHostTerminalGatesAndFakeAgent(t *testing.T) {
	f := newTeamFixture(t)
	_ = f.st.UpdateUserPlan(f.ownerID, "team")
	ownerToken := login(t, f.h, "owner@example.com")
	memberToken, _ := f.inviteAndAccept(t, ownerToken, "cmember@example.com", "member")
	adminToken, _ := f.inviteAndAccept(t, ownerToken, "cadmin@example.com", "admin")

	ticket := func(token string) (int, map[string]any) {
		return doJSON(t, f.h, "POST", "/api/v1/ws-ticket", token,
			map[string]any{"purpose": "host-terminal", "server_id": f.nodeID})
	}
	// Opt-in off: owner refused with host_tools_disabled.
	code, body := ticket(ownerToken)
	if code != http.StatusForbidden {
		t.Fatalf("ticket while disabled: %d %v", code, body)
	}
	if e, _ := body["error"].(map[string]any); e["code"] != "host_tools_disabled" {
		t.Fatalf("disabled code: %v", body)
	}
	// Enable, then member is refused (admin+ only).
	code, _ = doJSON(t, f.h, "PUT", "/api/v1/vps/"+f.nodeID+"/host", ownerToken,
		map[string]any{"enabled": true})
	if code != 200 {
		t.Fatalf("enable host tools: %d", code)
	}
	if code, _ = ticket(memberToken); code != http.StatusForbidden {
		t.Fatalf("member ticket: %d", code)
	}
	// Unknown node: 404, no existence leak.
	code, _ = doJSON(t, f.h, "POST", "/api/v1/ws-ticket", ownerToken,
		map[string]any{"purpose": "host-terminal", "server_id": "no-such-node"})
	if code != http.StatusNotFound {
		t.Fatalf("unknown node ticket: %d", code)
	}
	// Direct WS without ticket: 401.
	ts := httptest.NewServer(f.h)
	defer ts.Close()
	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")
	if _, resp, err := websocket.DefaultDialer.Dial(
		wsBase+"/api/v1/vps/"+f.nodeID+"/host/terminal", nil); err == nil ||
		resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no-ticket dial: err=%v resp=%v", err, resp)
	}

	// Fake agent.
	code, body = doJSON(t, f.h, "POST", "/api/v1/vps/"+f.nodeID+"/agent-token/rotate", ownerToken, nil)
	if code != 200 {
		t.Fatalf("rotate: %d %v", code, body)
	}
	agentToken, _ := body["agent_token"].(string)
	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/api/v1/agent/ws",
		http.Header{"Authorization": {"Bearer " + agentToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer agentWS.Close()
	var mu sync.Mutex
	var actions []string
	go func() {
		for {
			var cmd AgentCommand
			if err := agentWS.ReadJSON(&cmd); err != nil {
				return
			}
			mu.Lock()
			actions = append(actions, cmd.Action)
			mu.Unlock()
			if cmd.Action == "host_terminal_start" {
				var p struct {
					SessionID string `json:"session_id"`
				}
				_ = json.Unmarshal(cmd.Payload, &p)
				okTrue := true
				_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "command_result",
					CommandID: cmd.CommandID, OK: &okTrue, Data: json.RawMessage(`{"ok":true,"pty":true}`)})
				_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "terminal_data",
					SessionID: p.SessionID, DataB64: "cm9vdEB2cHM6IyA="}) // root@vps:#
			}
			if cmd.CommandID != "" && cmd.Action != "host_terminal_start" {
				okTrue := true
				_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "command_result",
					CommandID: cmd.CommandID, OK: &okTrue, Data: json.RawMessage(`{"ok":true}`)})
			}
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !f.srv.hub.AgentOnline(f.nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !f.srv.hub.AgentOnline(f.nodeID) {
		t.Fatal("fake agent never online")
	}

	// Admin ticket + browser socket round trip.
	code, body = ticket(adminToken)
	if code != http.StatusCreated {
		t.Fatalf("admin ticket: %d %v", code, body)
	}
	rawTicket, _ := body["ticket"].(string)
	browserWS, _, err := websocket.DefaultDialer.Dial(
		wsBase+"/api/v1/vps/"+f.nodeID+"/host/terminal?ticket="+rawTicket, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer browserWS.Close()
	_ = browserWS.SetReadDeadline(time.Now().Add(5 * time.Second))
	seen := map[string]bool{}
	for !(seen["terminal_ready"] && seen["terminal_data"]) {
		var msg AgentMessage
		if err := browserWS.ReadJSON(&msg); err != nil {
			t.Fatalf("browser read: %v (seen %v)", err, seen)
		}
		seen[msg.Event] = true
		if msg.Event == "terminal_data" && msg.DataB64 != "cm9vdEB2cHM6IyA=" {
			t.Fatalf("terminal_data payload: %q", msg.DataB64)
		}
	}
	// Keystrokes forward to the agent as host_terminal_input.
	if err := browserWS.WriteJSON(map[string]any{"type": "input", "data": "aWQK"}); err != nil {
		t.Fatal(err)
	}
	if err := browserWS.WriteJSON(map[string]any{"type": "close"}); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		joined := strings.Join(actions, ",")
		mu.Unlock()
		if strings.Contains(joined, "host_terminal_input") &&
			strings.Contains(joined, "host_terminal_close") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	joined := strings.Join(actions, ",")
	mu.Unlock()
	for _, want := range []string{"host_terminal_start", "host_terminal_input", "host_terminal_close"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("agent actions %q missing %s", joined, want)
		}
	}
	// Audit start/stop recorded.
	auditSeen := map[string]bool{}
	for _, e := range f.st.AuditEntries() {
		auditSeen[e.Action] = true
	}
	for _, want := range []string{"host.console.start", "host.console.stop"} {
		if !auditSeen[want] {
			t.Fatalf("missing audit %s", want)
		}
	}
	// Ticket is single-use: replay refused.
	if _, resp, err := websocket.DefaultDialer.Dial(
		wsBase+"/api/v1/vps/"+f.nodeID+"/host/terminal?ticket="+rawTicket, nil); err == nil ||
		resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ticket replay: err=%v resp=%v", err, resp)
	}
}
