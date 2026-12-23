package httpapi

// Git deploy API (audit #13): repo URL validation/SSRF guard, create
// flow with fake agent, deployment records, redeploy, degraded status
// reason, per-service status.

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func stubLookupIP(t *testing.T) {
	t.Helper()
	old := lookupIP
	lookupIP = func(host string) ([]net.IP, error) {
		switch host {
		case "github.com":
			return []net.IP{net.ParseIP("140.82.121.4")}, nil
		case "evil.example.com":
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		case "mixed.example.com":
			return []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("10.0.0.5")}, nil
		}
		return nil, errors.New("no such host")
	}
	t.Cleanup(func() { lookupIP = old })
}

func TestValidateGitConfig(t *testing.T) {
	stubLookupIP(t)
	good, msg := validateGitConfig(gitConfigRequest{RepoURL: "https://github.com/example/app.git"})
	if msg != "" || good.Branch != "main" || good.Port != 3000 {
		t.Fatalf("good config: %+v %q", good, msg)
	}
	for _, bad := range []gitConfigRequest{
		{RepoURL: ""},
		{RepoURL: "http://github.com/example/app.git"},
		{RepoURL: "git@github.com:example/app.git"},
		{RepoURL: "https://token@github.com/example/app.git"},
		{RepoURL: "https://localhost/example/app.git"},
		{RepoURL: "https://127.0.0.1/example/app.git"},
		{RepoURL: "https://10.0.0.5/example/app.git"},
		{RepoURL: "https://evil.example.com/app.git"},
		{RepoURL: "https://mixed.example.com/app.git"},
		{RepoURL: "https://unresolvable.example.org/app.git"},
		{RepoURL: "https://github.com/x/y.git", Branch: "-rf"},
		{RepoURL: "https://github.com/x/y.git", Branch: "a..b"},
		{RepoURL: "https://github.com/x/y.git", Port: 70000},
		{RepoURL: "https://github.com/x/y.git", StartCommand: "node a\nrm -rf /"},
	} {
		if _, msg := validateGitConfig(bad); msg == "" {
			t.Fatalf("bad config accepted: %+v", bad)
		}
	}
}

func TestGitDeployFlowWithFakeAgent(t *testing.T) {
	stubLookupIP(t)
	f := newTeamFixture(t)
	ownerToken := login(t, f.h, "owner@example.com")

	// Fake agent: git_deploy succeeds, create reports degraded first
	// (readiness), service_status returns two services.
	ts := httptest.NewServer(f.h)
	defer ts.Close()
	code, body := doJSON(t, f.h, "POST", "/api/v1/vps/"+f.nodeID+"/agent-token/rotate", ownerToken, nil)
	agentToken, _ := body["agent_token"].(string)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"
	agentWS, _, err := websocket.DefaultDialer.Dial(wsURL,
		http.Header{"Authorization": {"Bearer " + agentToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer agentWS.Close()
	var mu sync.Mutex
	createCount := 0
	go func() {
		for {
			var cmd AgentCommand
			if err := agentWS.ReadJSON(&cmd); err != nil {
				return
			}
			okTrue := true
			msg := AgentMessage{Type: "event", Event: "command_result",
				ServerID: cmd.Server.ID, CommandID: cmd.CommandID, OK: &okTrue}
			switch cmd.Action {
			case "git_deploy":
				msg.Data = json.RawMessage(`{"log":"cloning\nbuild succeeded","commit":"abc123"}`)
			case "create":
				mu.Lock()
				createCount++
				n := createCount
				mu.Unlock()
				if n == 1 {
					msg.Status = "degraded"
					msg.Error = "service node not accepting connections on port 3000 yet (readiness timeout after 1m30s)"
					okFalse := false
					msg.OK = &okFalse
				} else {
					msg.Status = "online"
				}
				msg.ContainerID = "fake-node-1"
			case "service_status":
				msg.Data = json.RawMessage(`{"services":[{"name":"node","image":"oz-git-x:latest","main":true,"status":"running","ready":true,"container_port":3000,"stats":{"cpu_percent":3,"memory_mb":80}}]}`)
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

	// Node app without git config is refused.
	code, body = doJSON(t, f.h, "POST", "/api/v1/apps", ownerToken, map[string]any{
		"name": "nodeapp", "node_id": f.nodeID, "template_slug": "node-app"})
	if code != http.StatusBadRequest {
		t.Fatalf("node-app without git: %d %v", code, body)
	}
	// Private-IP repo refused.
	code, _ = doJSON(t, f.h, "POST", "/api/v1/apps", ownerToken, map[string]any{
		"name": "nodeapp", "node_id": f.nodeID, "template_slug": "node-app",
		"git": map[string]any{"repo_url": "https://127.0.0.1/x/y.git"}})
	if code != http.StatusBadRequest {
		t.Fatalf("ssrf repo: %d", code)
	}

	code, body = doJSON(t, f.h, "POST", "/api/v1/apps", ownerToken, map[string]any{
		"name": "nodeapp", "node_id": f.nodeID, "template_slug": "node-app",
		"git": map[string]any{
			"repo_url": "https://github.com/example/app.git", "branch": "main",
			"build_command": "npm run build", "start_command": "node index.js", "port": 3000,
		}})
	if code != http.StatusCreated {
		t.Fatalf("create git app: %d %v", code, body)
	}
	app := body["app"].(map[string]any)
	appID := app["id"].(string)
	if git, _ := app["git"].(map[string]any); git["repo_url"] != "https://github.com/example/app.git" {
		t.Fatalf("app git config: %v", app)
	}
	if body["deployment"] == nil {
		t.Fatalf("no deployment in create response: %v", body)
	}

	// Deployment completes; app degraded with reason (first create).
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		code, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+appID+"/deployments", ownerToken, nil)
		deps, _ := body["deployments"].([]any)
		if len(deps) == 1 {
			dep := deps[0].(map[string]any)
			if dep["status"] == "succeeded" && dep["commit"] == "abc123" &&
				strings.Contains(dep["log"].(string), "build succeeded") {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	code, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+appID, ownerToken, nil)
	app = body["app"].(map[string]any)
	// Status lands via hub message; poll briefly.
	deadline = time.Now().Add(3 * time.Second)
	for app["status"] != "degraded" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		_, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+appID, ownerToken, nil)
		app = body["app"].(map[string]any)
	}
	if app["status"] != "degraded" || !strings.Contains(app["status_reason"].(string), "readiness timeout") {
		t.Fatalf("degraded app: %v", app)
	}
	if services, _ := app["services"].([]any); len(services) != 1 {
		t.Fatalf("app services in detail: %v", app["services"])
	}

	// Per-service live status.
	code, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+appID+"/services", ownerToken, nil)
	services, _ := body["services"].([]any)
	if code != 200 || len(services) != 1 || body["agent_online"] != true {
		t.Fatalf("services: %d %v", code, body)
	}
	if svc := services[0].(map[string]any); svc["ready"] != true || svc["stats"] == nil {
		t.Fatalf("service entry: %v", svc)
	}

	// Redeploy: second deployment, app comes online, reason cleared.
	code, body = doJSON(t, f.h, "POST", "/api/v1/apps/"+appID+"/redeploy", ownerToken, nil)
	if code != http.StatusAccepted {
		t.Fatalf("redeploy: %d %v", code, body)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+appID, ownerToken, nil)
		app = body["app"].(map[string]any)
		if app["status"] == "online" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if app["status"] != "online" {
		t.Fatalf("after redeploy status: %v", app)
	}
	code, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+appID+"/deployments", ownerToken, nil)
	if deps, _ := body["deployments"].([]any); len(deps) != 2 {
		t.Fatalf("deployments after redeploy: %v", body)
	}

	// Git config update validates too.
	code, _ = doJSON(t, f.h, "PUT", "/api/v1/apps/"+appID+"/git", ownerToken,
		map[string]any{"repo_url": "https://evil.example.com/x.git"})
	if code != http.StatusBadRequest {
		t.Fatalf("git update ssrf: %d", code)
	}
	code, body = doJSON(t, f.h, "PUT", "/api/v1/apps/"+appID+"/git", ownerToken,
		map[string]any{"repo_url": "https://github.com/example/app2.git", "branch": "dev", "port": 4000})
	if code != 200 {
		t.Fatalf("git update: %d %v", code, body)
	}
}
