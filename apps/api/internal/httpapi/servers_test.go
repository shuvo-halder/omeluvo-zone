package httpapi

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func TestAllocatePort(t *testing.T) {
	if p, ok := allocatePort(map[int]bool{}, 25565); !ok || p != 25565 {
		t.Fatalf("free default: %d %v", p, ok)
	}
	if p, ok := allocatePort(map[int]bool{25565: true, 25566: true}, 25565); !ok || p != 25567 {
		t.Fatalf("next free: %d %v", p, ok)
	}
	if p, ok := allocatePort(map[int]bool{65535: true}, 65535); !ok || p != 20000 {
		t.Fatalf("wrap: %d %v", p, ok)
	}
}

// Full Phase 1 routing test with a fake agent on the real WS channel.
func TestServerLifecycleWithFakeAgent(t *testing.T) {
	cfg := config.Config{WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:8080"}
	srv := New(cfg, store.NewMemoryStore(), log.New(io.Discard, "", 0))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	h := srv.Handler()

	_, body := doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": "mc@example.com", "password": "password123", "name": "MC"})
	token, _ := body["token"].(string)
	_, body = doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps1"})
	joinToken, _ := body["join_token"].(string)
	code, body := doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
		"join_token": joinToken, "hostname": "vps1", "os": "linux", "arch": "amd64",
		"agent_version": "test", "capacity": map[string]any{"cpu_cores": 4, "memory_mb": 8192, "disk_mb": 51200}})
	if code != http.StatusCreated {
		t.Fatalf("agent register %d %v", code, body)
	}
	agentToken, _ := body["agent_token"].(string)
	nodeID, _ := body["node_id"].(string)

	// Create before agent WS connects -> 503 node_offline.
	code, body = doJSON(t, h, "POST", "/api/v1/servers", token, map[string]any{
		"name": "Survival", "node_id": nodeID, "template_slug": "minecraft-java", "memory_mb": 2048})
	if code != http.StatusServiceUnavailable {
		t.Fatalf("create with offline agent: %d %v", code, body)
	}

	// Fake agent connects and answers commands.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"
	header := http.Header{"Authorization": {"Bearer " + agentToken}}
	agentWS, _, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		t.Fatalf("agent ws dial: %v", err)
	}
	defer agentWS.Close()
	commands := make(chan AgentCommand, 32)
	go func() {
		for {
			var cmd AgentCommand
			if err := agentWS.ReadJSON(&cmd); err != nil {
				return
			}
			commands <- cmd
			okTrue := true
			status := map[string]string{
				"create": "online", "start": "online", "restart": "online",
				"stop": "offline", "kill": "offline", "remove": "offline",
			}[cmd.Action]
			_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "command_result",
				ServerID: cmd.Server.ID, Status: status, ContainerID: "fake-container-1",
				CommandID: cmd.CommandID, OK: &okTrue})
			if cmd.Action == "console_input" {
				_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "console",
					ServerID: cmd.Server.ID, Line: "echo: " + cmd.Input})
			}
			if cmd.Action == "stats" {
				_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "stats",
					ServerID: cmd.Server.ID, Stats: &ServerStats{CPUPercent: 12.5, MemoryMB: 900}})
			}
		}
	}()
	// Wait until hub sees the agent.
	deadline := time.Now().Add(3 * time.Second)
	for !srv.hub.AgentOnline(nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !srv.hub.AgentOnline(nodeID) {
		t.Fatal("agent never came online in hub")
	}

	// Templates list.
	code, body = doJSON(t, h, "GET", "/api/v1/templates", token, nil)
	if code != 200 || len(body["templates"].([]any)) != 1 {
		t.Fatalf("templates %d %v", code, body)
	}

	// Create server -> command to agent with spec.
	code, body = doJSON(t, h, "POST", "/api/v1/servers", token, map[string]any{
		"name": "Survival", "node_id": nodeID, "template_slug": "minecraft-java", "memory_mb": 2048})
	if code != http.StatusCreated {
		t.Fatalf("create %d %v", code, body)
	}
	server := body["server"].(map[string]any)
	serverID := server["id"].(string)
	if server["port"].(float64) != 25565 || server["status"] != "installing" {
		t.Fatalf("unexpected server: %v", server)
	}
	select {
	case cmd := <-commands:
		if cmd.Action != "create" || cmd.Server.Image != "itzg/minecraft-server:latest" ||
			cmd.Server.Env["EULA"] != "TRUE" || cmd.Server.Port != 25565 || cmd.Server.MemoryMB != 2048 {
			t.Fatalf("bad create command: %+v", cmd)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("agent received no create command")
	}
	// Status event applied.
	deadline = time.Now().Add(3 * time.Second)
	for {
		_, body = doJSON(t, h, "GET", "/api/v1/servers/"+serverID, token, nil)
		if body["server"].(map[string]any)["status"] == "online" || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := body["server"].(map[string]any)["status"]; got != "online" {
		t.Fatalf("status=%v want online", got)
	}

	// Console WS: input forwarded, echo broadcast back.
	consoleWS, _, err := websocket.DefaultDialer.Dial(
		"ws"+strings.TrimPrefix(ts.URL, "http")+"/api/v1/servers/"+serverID+"/console?token="+token, nil)
	if err != nil {
		t.Fatalf("console dial: %v", err)
	}
	defer consoleWS.Close()
	_ = consoleWS.WriteJSON(map[string]string{"type": "input", "input": "say hello"})
	_ = consoleWS.SetReadDeadline(time.Now().Add(3 * time.Second))
	sawEcho := false
	for !sawEcho {
		var msg AgentMessage
		if err := consoleWS.ReadJSON(&msg); err != nil {
			t.Fatalf("console read: %v", err)
		}
		if msg.Event == "console" && strings.Contains(msg.Line, "say hello") {
			sawEcho = true
		}
	}
	// Drain console_attach + console_input commands.
drain:
	for {
		select {
		case <-commands:
		case <-time.After(200 * time.Millisecond):
			break drain
		}
	}

	// Power stop.
	code, _ = doJSON(t, h, "POST", "/api/v1/servers/"+serverID+"/power", token,
		map[string]any{"action": "stop"})
	if code != http.StatusAccepted {
		t.Fatalf("power stop %d", code)
	}
	select {
	case cmd := <-commands:
		if cmd.Action != "stop" {
			t.Fatalf("power command=%s", cmd.Action)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no stop command")
	}

	// Stats passthrough (request then cached value).
	_, _ = doJSON(t, h, "GET", "/api/v1/servers/"+serverID+"/stats", token, nil)
	deadline = time.Now().Add(3 * time.Second)
	for {
		_, body = doJSON(t, h, "GET", "/api/v1/servers/"+serverID+"/stats", token, nil)
		if body["stats"] != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if body["stats"] == nil {
		t.Fatal("stats never arrived")
	}

	// Free plan: 3 servers max. Two more creates (ports 25566/25567), 4th 403.
	for i, wantPort := range []float64{25566, 25567} {
		code, body = doJSON(t, h, "POST", "/api/v1/servers", token, map[string]any{
			"name": "Extra", "node_id": nodeID, "template_slug": "minecraft-java"})
		if code != http.StatusCreated {
			t.Fatalf("extra create %d: %d %v", i, code, body)
		}
		if got := body["server"].(map[string]any)["port"].(float64); got != wantPort {
			t.Fatalf("extra port=%v want %v", got, wantPort)
		}
	}
	code, body = doJSON(t, h, "POST", "/api/v1/servers", token, map[string]any{
		"name": "TooMany", "node_id": nodeID, "template_slug": "minecraft-java"})
	if code != http.StatusForbidden {
		t.Fatalf("4th server on free plan: %d %v", code, body)
	}
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "plan_limit_exceeded" {
		t.Fatalf("limit error code: %v", body)
	}

	// Ownership: another user cannot see/delete the server.
	_, body = doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": "other@example.com", "password": "password123", "name": "Other"})
	otherToken, _ := body["token"].(string)
	code, _ = doJSON(t, h, "GET", "/api/v1/servers/"+serverID, otherToken, nil)
	if code != http.StatusNotFound {
		t.Fatalf("foreign server visible: %d", code)
	}

	// Delete.
	code, body = doJSON(t, h, "DELETE", "/api/v1/servers/"+serverID, token, nil)
	if code != 200 || body["agent_notified"] != true {
		t.Fatalf("delete %d %v", code, body)
	}
	code, _ = doJSON(t, h, "GET", "/api/v1/servers/"+serverID, token, nil)
	if code != http.StatusNotFound {
		t.Fatalf("deleted server still visible: %d", code)
	}

	// Audit entries exist for create/power/delete.
	actions := map[string]bool{}
	for _, e := range srv.store.AuditEntries() {
		actions[e.Action] = true
	}
	for _, want := range []string{"server.create", "server.power.stop", "server.delete"} {
		if !actions[want] {
			t.Fatalf("audit missing %s (have %v)", want, actions)
		}
	}
	_ = json.Marshal
}
