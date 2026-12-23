package httpapi

// Private GitHub repo deploy: token validation, encrypted storage,
// write-only API, decrypted only into the agent git_deploy payload,
// keep/replace/clear on git config update.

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

const testGitToken = "github_pat_11ABCDEFG0aBcDeFgHiJkL_mNoPqRsTuVwXyZ0123456789"

func TestValidateGitToken(t *testing.T) {
	stubLookupIP(t)
	if _, msg := validateGitConfig(gitConfigRequest{
		RepoURL: "https://github.com/example/private.git", GitHubToken: testGitToken,
	}); msg != "" {
		t.Fatalf("github token config rejected: %s", msg)
	}
	for _, bad := range []gitConfigRequest{
		{RepoURL: "https://gitlab.com/example/private.git", GitHubToken: testGitToken},
		{RepoURL: "https://github.com/example/private.git", GitHubToken: "short"},
		{RepoURL: "https://github.com/example/private.git", GitHubToken: "has space in token value ok?"[:24]},
	} {
		if _, msg := validateGitConfig(bad); msg == "" {
			t.Fatalf("bad token config accepted: %+v", bad)
		}
	}
}

func TestPrivateGitTokenFlow(t *testing.T) {
	stubLookupIP(t)
	f := newTeamFixture(t)
	f.srv.cfg.SecretEncryptionKey = "test-encryption-key-for-git-token"
	ownerToken := login(t, f.h, "owner@example.com")

	ts := httptest.NewServer(f.h)
	defer ts.Close()
	_, body := doJSON(t, f.h, "POST", "/api/v1/vps/"+f.nodeID+"/agent-token/rotate", ownerToken, nil)
	agentToken, _ := body["agent_token"].(string)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"
	agentWS, _, err := websocket.DefaultDialer.Dial(wsURL,
		http.Header{"Authorization": {"Bearer " + agentToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer agentWS.Close()
	var mu sync.Mutex
	var payloads []string
	go func() {
		for {
			var cmd AgentCommand
			if err := agentWS.ReadJSON(&cmd); err != nil {
				return
			}
			okTrue := true
			msg := AgentMessage{Type: "event", Event: "command_result",
				ServerID: cmd.Server.ID, CommandID: cmd.CommandID, OK: &okTrue}
			if cmd.Action == "git_deploy" {
				mu.Lock()
				payloads = append(payloads, string(cmd.Payload))
				mu.Unlock()
				msg.Data = json.RawMessage(`{"log":"cloning","commit":"abc123"}`)
			} else {
				msg.Status = "online"
				msg.Data = json.RawMessage(`{"ok":true}`)
			}
			_ = agentWS.WriteJSON(msg)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !f.srv.hub.AgentOnline(f.nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	code, body := doJSON(t, f.h, "POST", "/api/v1/apps", ownerToken, map[string]any{
		"name": "privapp", "node_id": f.nodeID, "template_slug": "node-app",
		"git": map[string]any{
			"repo_url": "https://github.com/example/private.git", "branch": "main",
			"start_command": "npm start", "port": 3000, "github_token": testGitToken,
		}})
	if code != http.StatusCreated {
		t.Fatalf("create private git app: %d %v", code, body)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), testGitToken) {
		t.Fatal("create response leaked the GitHub token")
	}
	app := body["app"].(map[string]any)
	appID := app["id"].(string)
	if git, _ := app["git"].(map[string]any); git["token_set"] != true {
		t.Fatalf("token_set not reported: %v", app["git"])
	}
	stored, ok := f.srv.store.ServerByID(appID)
	if !ok || stored.GitTokenEnc == "" || strings.Contains(stored.GitTokenEnc, testGitToken) ||
		!strings.HasPrefix(stored.GitTokenEnc, "enc:v1:") {
		t.Fatalf("token not encrypted at rest: %q", stored.GitTokenEnc)
	}

	// Agent payload carries the decrypted token for clone.
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(payloads)
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	if len(payloads) != 1 || !strings.Contains(payloads[0], testGitToken) {
		t.Fatalf("agent payload missing token: %v", payloads)
	}
	mu.Unlock()

	// Update without token keeps it; response still never shows it.
	code, body = doJSON(t, f.h, "PUT", "/api/v1/apps/"+appID+"/git", ownerToken,
		map[string]any{"repo_url": "https://github.com/example/private.git", "branch": "dev", "port": 3000})
	raw, _ = json.Marshal(body)
	if code != 200 || strings.Contains(string(raw), testGitToken) {
		t.Fatalf("git update keep token: %d %v", code, body)
	}
	if stored, _ = f.srv.store.ServerByID(appID); stored.GitTokenEnc == "" {
		t.Fatal("empty-token update cleared the saved token")
	}
	// Moving to a non-GitHub host with a saved token is refused.
	code, _ = doJSON(t, f.h, "PUT", "/api/v1/apps/"+appID+"/git", ownerToken,
		map[string]any{"repo_url": "https://gitlab.com/example/private.git", "port": 3000})
	if code != http.StatusBadRequest {
		t.Fatalf("non-github host with saved token: %d", code)
	}
	// Clear removes it.
	code, body = doJSON(t, f.h, "PUT", "/api/v1/apps/"+appID+"/git", ownerToken,
		map[string]any{"repo_url": "https://github.com/example/private.git", "port": 3000,
			"clear_github_token": true})
	if code != 200 {
		t.Fatalf("clear token: %d %v", code, body)
	}
	if stored, _ = f.srv.store.ServerByID(appID); stored.GitTokenEnc != "" {
		t.Fatal("clear_github_token did not remove the token")
	}
	if git, _ := body["app"].(map[string]any)["git"].(map[string]any); git["token_set"] != false {
		t.Fatalf("token_set after clear: %v", git)
	}
}
