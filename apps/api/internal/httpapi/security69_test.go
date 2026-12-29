package httpapi

// Audit #69: TOTP replay, per-account login backoff, env encryption +
// member masking, DB public-port range, audit coverage, error leakage,
// chunked file transfer.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func auditActions(s *Server) map[string]bool {
	out := map[string]bool{}
	for _, e := range s.store.AuditEntries() {
		out[e.Action] = true
	}
	return out
}

func TestTOTPReplayRejectedAndAudited(t *testing.T) {
	s, h := phase5Server(t, func(cfg *config.Config) { cfg.SecretEncryptionKey = "test-key" })
	token := registerPhase5(t, h, "replay@example.com")

	// Failed login is audited with the actor resolved.
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "replay@example.com", "password": "wrong-password1",
	}); code != http.StatusUnauthorized {
		t.Fatalf("bad login: %d", code)
	}

	code, body := doJSON(t, h, "POST", "/api/v1/auth/2fa/enroll", token, map[string]any{"password": "password123"})
	if code != http.StatusOK {
		t.Fatalf("enroll: %d %v", code, body)
	}
	secret, _ := body["secret"].(string)
	good, err := auth.TOTPCode(secret, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/auth/2fa/verify", token,
		map[string]any{"code": good}); code != http.StatusOK {
		t.Fatalf("verify: %d %v", code, body)
	}
	// First login with the code works; replaying it must not.
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "replay@example.com", "password": "password123", "totp_code": good,
	}); code != http.StatusOK {
		t.Fatalf("login with totp: %d", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "replay@example.com", "password": "password123", "totp_code": good,
	}); code != http.StatusUnauthorized {
		t.Fatalf("replayed totp login: %d, want 401", code)
	}
	// Disable with the next step's code (within the ±1 window).
	next, err := auth.TOTPCode(secret, time.Now().UTC().Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/auth/2fa/disable", token, map[string]any{
		"password": "password123", "code": next,
	}); code != http.StatusOK {
		t.Fatalf("disable: %d %v", code, body)
	}
	// Password change is audited too.
	if code, body := doJSON(t, h, "POST", "/api/v1/auth/change-password", token, map[string]any{
		"current_password": "password123", "new_password": "NewPassword456",
	}); code != http.StatusOK {
		t.Fatalf("change password: %d %v", code, body)
	}
	actions := auditActions(s)
	for _, want := range []string{
		"auth.login_failed", "auth.login", "auth.two_factor_enabled",
		"auth.totp_replay_rejected", "auth.two_factor_disabled",
		"auth.password_changed",
	} {
		if !actions[want] {
			t.Errorf("missing audit action %s (have %v)", want, actions)
		}
	}
}

func TestLoginBackoffPerAccount(t *testing.T) {
	_, h := phase5Server(t, nil)
	registerPhase5(t, h, "backoff@example.com")
	for i := 0; i < loginBackoffThreshold; i++ {
		if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
			"email": "backoff@example.com", "password": "wrong-password1",
		}); code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i, code)
		}
	}
	// Even the correct password is locked out now.
	code, body := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "backoff@example.com", "password": "password123",
	})
	if code != http.StatusTooManyRequests {
		t.Fatalf("locked login: %d %v, want 429", code, body)
	}
	// Unknown accounts lock identically (no enumeration oracle).
	for i := 0; i < loginBackoffThreshold; i++ {
		doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
			"email": "ghost@example.com", "password": "wrong-password1",
		})
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "ghost@example.com", "password": "wrong-password1",
	}); code != http.StatusTooManyRequests {
		t.Fatalf("unknown-account lockout: %d, want 429", code)
	}
	// A different account is unaffected.
	registerPhase5(t, h, "other@example.com")
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "other@example.com", "password": "password123",
	}); code != http.StatusOK {
		t.Fatalf("unrelated account login: %d", code)
	}
}

func TestLoginGuardUnit(t *testing.T) {
	g := newLoginGuard()
	now := time.Now().UTC()
	for i := 0; i < loginBackoffThreshold-1; i++ {
		g.recordFailure("a@example.com", now)
	}
	if g.retryAfter("a@example.com", now) != 0 {
		t.Fatal("locked before threshold")
	}
	g.recordFailure("a@example.com", now)
	if wait := g.retryAfter("a@example.com", now); wait <= 0 || wait > loginBackoffBase {
		t.Fatalf("wait after threshold: %v", wait)
	}
	// Next failure doubles the lock.
	g.recordFailure("a@example.com", now)
	if wait := g.retryAfter("a@example.com", now); wait <= loginBackoffBase {
		t.Fatalf("backoff did not grow: %v", wait)
	}
	g.recordSuccess("a@example.com")
	if g.retryAfter("a@example.com", now) != 0 {
		t.Fatal("success did not clear backoff")
	}
}

func TestEnvEncryptedAtRestAndMaskedForMember(t *testing.T) {
	f := newTeamFixture(t)
	f.srv.cfg.SecretEncryptionKey = "test-key"
	ownerToken := login(t, f.h, "owner@example.com")
	memberToken, _ := f.inviteAndAccept(t, ownerToken, "member@example.com", "member")
	adminToken, _ := f.inviteAndAccept(t, ownerToken, "admin@example.com", "admin")

	code, body := doJSON(t, f.h, "PUT", "/api/v1/apps/"+f.appID+"/env", ownerToken,
		map[string]any{"env": map[string]any{"API_KEY": "s3cr3t-value"}})
	if code != http.StatusOK {
		t.Fatalf("owner env update: %d %v", code, body)
	}
	// Stored value is ciphertext, never the plaintext.
	stored, _ := f.st.ServerByID(f.appID)
	if got := stored.Env["API_KEY"]; !strings.HasPrefix(got, "enc:v1:") || strings.Contains(got, "s3cr3t") {
		t.Fatalf("env not encrypted at rest: %q", got)
	}
	// Owner and admin see the value; member sees the mask.
	for name, tok := range map[string]string{"owner": ownerToken, "admin": adminToken} {
		_, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+f.appID, tok, nil)
		env := body["app"].(map[string]any)["env"].(map[string]any)
		if env["API_KEY"] != "s3cr3t-value" {
			t.Fatalf("%s env: %v", name, env)
		}
	}
	_, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+f.appID, memberToken, nil)
	env := body["app"].(map[string]any)["env"].(map[string]any)
	if env["API_KEY"] != envMask {
		t.Fatalf("member env not masked: %v", env)
	}
	// Member submits the mask back plus a new key: masked value is
	// preserved, new key is stored (encrypted).
	code, body = doJSON(t, f.h, "PUT", "/api/v1/apps/"+f.appID+"/env", memberToken,
		map[string]any{"env": map[string]any{"API_KEY": envMask, "NEW_KEY": "fresh"}})
	if code != http.StatusOK {
		t.Fatalf("member env update: %d %v", code, body)
	}
	_, body = doJSON(t, f.h, "GET", "/api/v1/apps/"+f.appID, ownerToken, nil)
	env = body["app"].(map[string]any)["env"].(map[string]any)
	if env["API_KEY"] != "s3cr3t-value" || env["NEW_KEY"] != "fresh" {
		t.Fatalf("env after member update: %v", env)
	}
	stored, _ = f.st.ServerByID(f.appID)
	for k, v := range stored.Env {
		if v != "" && !strings.HasPrefix(v, "enc:v1:") {
			t.Fatalf("stored env %s not encrypted: %q", k, v)
		}
	}
	// The agent spec carries decrypted values.
	spec := f.srv.specFor(stored)
	found := false
	for _, svc := range spec.Services {
		if svc.Main && svc.Env["API_KEY"] == "s3cr3t-value" {
			found = true
		}
	}
	if !found {
		t.Fatalf("spec env not decrypted: %+v", spec.Services)
	}
}

func TestDatabasePublicPortUsesHighRange(t *testing.T) {
	f := newTeamFixture(t)
	ownerToken := login(t, f.h, "owner@example.com")
	tpl, _ := f.st.TemplateBySlug("postgresql")
	dbID := auth.NewID()
	if err := f.st.CreateServer(store.Server{ID: dbID, OwnerID: f.ownerID, NodeID: f.nodeID,
		TemplateID: tpl.ID, TemplateSlug: tpl.Slug, Name: "db", Status: store.ServerStatusOnline,
		Env: map[string]string{}, Stack: tpl.Stack,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	code, body := doJSON(t, f.h, "POST", "/api/v1/apps/"+dbID+"/public-port", ownerToken,
		map[string]any{"enabled": true})
	if code != http.StatusOK {
		t.Fatalf("public port: %d %v", code, body)
	}
	port := int(body["app"].(map[string]any)["port"].(float64))
	if port < 20000 || port == tpl.DefaultPort {
		t.Fatalf("db public port %d, want 20000+ range (not native %d)", port, tpl.DefaultPort)
	}
}

func TestAgentTokenRotateRevokeAudited(t *testing.T) {
	f := newTeamFixture(t)
	ownerToken := login(t, f.h, "owner@example.com")
	if code, body := doJSON(t, f.h, "POST", "/api/v1/nodes/"+f.nodeID+"/agent-token/rotate",
		ownerToken, nil); code != http.StatusOK {
		t.Fatalf("rotate: %d %v", code, body)
	}
	if code, body := doJSON(t, f.h, "POST", "/api/v1/nodes/"+f.nodeID+"/agent-token/revoke",
		ownerToken, nil); code != http.StatusOK {
		t.Fatalf("revoke: %d %v", code, body)
	}
	actions := auditActions(f.srv)
	if !actions["agent.token_rotated"] || !actions["agent.token_revoked"] {
		t.Fatalf("missing token audit actions: %v", actions)
	}
}

func TestInternalErrorDoesNotLeak(t *testing.T) {
	var logBuf bytes.Buffer
	s := &Server{logger: log.New(&logBuf, "", 0)}
	rec := httptest.NewRecorder()
	s.internalError(rec, http.StatusInternalServerError, "internal_error",
		"Could not save. Please try again.",
		errors.New("pq: password authentication failed for host=db.internal"))
	if strings.Contains(rec.Body.String(), "db.internal") ||
		strings.Contains(rec.Body.String(), "password authentication") {
		t.Fatalf("internal error leaked to client: %s", rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), "db.internal") {
		t.Fatal("detail not logged server-side")
	}
}

// Chunked upload/download through a fake agent that records chunk
// sizes and reassembles; every WS message stays far under 8 MiB.
func TestChunkedFileTransfer(t *testing.T) {
	cfg := config.Config{WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:8080",
		SecretEncryptionKey: "test-key"}
	st := store.NewMemoryStore()
	srv := New(cfg, st, log.New(io.Discard, "", 0))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	h := srv.Handler()

	_, body := doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": "chunk@example.com", "password": "password123", "name": "Chunk"})
	token, _ := body["token"].(string)
	_, body = doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps1"})
	joinToken, _ := body["join_token"].(string)
	_, body = doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
		"join_token": joinToken, "hostname": "vps1", "os": "linux", "arch": "amd64",
		"agent_version": "test", "capacity": map[string]any{"cpu_cores": 4, "memory_mb": 8192, "disk_mb": 51200}})
	agentToken, _ := body["agent_token"].(string)
	nodeID, _ := body["node_id"].(string)

	// 2 MiB of deterministic content.
	content := make([]byte, 2<<20)
	for i := range content {
		content[i] = byte(i % 251)
	}
	var uploaded bytes.Buffer
	maxChunk := 0
	agentWS, _, err := websocket.DefaultDialer.Dial(
		"ws"+strings.TrimPrefix(ts.URL, "http")+"/api/v1/agent/ws",
		http.Header{"Authorization": {"Bearer " + agentToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer agentWS.Close()
	go func() {
		for {
			var cmd AgentCommand
			if err := agentWS.ReadJSON(&cmd); err != nil {
				return
			}
			okTrue := true
			msg := AgentMessage{Type: "event", Event: "command_result",
				ServerID: cmd.Server.ID, CommandID: cmd.CommandID, OK: &okTrue}
			var p fileOpRequest
			_ = json.Unmarshal(cmd.Payload, &p)
			switch {
			case cmd.Action == "create":
				msg.Status = "online"
			case p.Op == "upload_chunk":
				if len(p.DataB64) > maxChunk {
					maxChunk = len(p.DataB64)
				}
				raw, _ := base64.StdEncoding.DecodeString(p.DataB64)
				uploaded.Write(raw)
				msg.Data, _ = json.Marshal(map[string]any{"ok": true, "size": uploaded.Len()})
			case p.Op == "download":
				end := min(p.Offset+p.Limit, int64(len(content)))
				msg.Data, _ = json.Marshal(map[string]any{
					"data_b64": base64.StdEncoding.EncodeToString(content[p.Offset:end]),
					"filename": "big.bin", "size": len(content),
					"offset": p.Offset, "eof": end == int64(len(content)),
				})
			default:
				msg.Data = json.RawMessage(`{"ok":true}`)
			}
			_ = agentWS.WriteJSON(msg)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !srv.hub.AgentOnline(nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	code, body := doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "Site", "node_id": nodeID, "template_slug": "static-site"})
	if code != http.StatusCreated {
		t.Fatalf("create app %d %v", code, body)
	}
	appID := body["app"].(map[string]any)["id"].(string)

	code, body = doJSON(t, h, "POST", "/api/v1/apps/"+appID+"/files", token, map[string]any{
		"op": "upload", "path": "big.bin",
		"data_b64": base64.StdEncoding.EncodeToString(content)})
	if code != http.StatusOK {
		t.Fatalf("chunked upload: %d %v", code, body)
	}
	if !bytes.Equal(uploaded.Bytes(), content) {
		t.Fatalf("uploaded %d bytes, want %d identical", uploaded.Len(), len(content))
	}
	if maxChunk > fileChunkB64Chars {
		t.Fatalf("upload chunk %d chars exceeds cap %d", maxChunk, fileChunkB64Chars)
	}

	code, body = doJSON(t, h, "POST", "/api/v1/apps/"+appID+"/files", token, map[string]any{
		"op": "download", "path": "big.bin"})
	if code != http.StatusOK {
		t.Fatalf("chunked download: %d %v", code, body)
	}
	got, err := base64.StdEncoding.DecodeString(body["data_b64"].(string))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("download mismatch: %d bytes err=%v", len(got), err)
	}
	if agentWSReadLimit != 8<<20 {
		t.Fatalf("agent WS read limit %d, want 8MiB", agentWSReadLimit)
	}
}
