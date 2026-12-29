package httpapi

// Audit #77 (+ secret bits of #80) regression tests.

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

// Item 1+2: API keys die on password change/reset and admin
// session-revoke; suspended users' keys are rejected (but restored
// on unsuspend, since suspension does not revoke).
func TestAPIKeysRevokedOnPasswordChangeAndSuspendedRejected(t *testing.T) {
	_, st, h := developerServer(t)
	token, userID := registerUser(t, h, "keys77@example.com")
	key, _ := createKey(t, h, token, "read")
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", key, nil); code != 200 {
		t.Fatalf("key before: %d", code)
	}
	// Suspended: key rejected with account_suspended, session still logs in.
	if err := st.SetUserSuspended(userID, true, "test", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	code, body := doJSON(t, h, "GET", "/api/v1/me", key, nil)
	if code != http.StatusForbidden {
		t.Fatalf("suspended key: %d %v, want 403", code, body)
	}
	if e, _ := body["error"].(map[string]any); e["code"] != "account_suspended" {
		t.Fatalf("suspended key code: %v", body)
	}
	if err := st.SetUserSuspended(userID, false, "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", key, nil); code != 200 {
		t.Fatalf("key after unsuspend: %d, want 200 (not revoked)", code)
	}
	// Password change revokes the key permanently.
	code, body = doJSON(t, h, "POST", "/api/v1/auth/change-password", token, map[string]any{
		"current_password": "password123", "new_password": "NewPassword456"})
	if code != 200 {
		t.Fatalf("change password: %d %v", code, body)
	}
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", key, nil); code != http.StatusUnauthorized {
		t.Fatalf("key after password change: %d, want 401", code)
	}
}

func TestAPIKeysRevokedOnPasswordResetAndAdminRevoke(t *testing.T) {
	s, h, logs := passwordServer(t, nil)
	token, _ := registerUser(t, h, "reset77@example.com")
	// createKey needs the developerServer handler shape only; same API.
	key, _ := createKey(t, h, token, "write")
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/forgot-password", "",
		map[string]any{"email": "reset77@example.com"}); code != 200 {
		t.Fatalf("forgot: %d", code)
	}
	resetToken := waitResetTokens(t, logs, 1)[0]
	if code, body := doJSON(t, h, "POST", "/api/v1/auth/reset-password", "",
		map[string]any{"token": resetToken, "password": "NewPassword456"}); code != 200 {
		t.Fatalf("reset: %d %v", code, body)
	}
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", key, nil); code != http.StatusUnauthorized {
		t.Fatalf("key after reset: %d, want 401", code)
	}
	_ = s

	// Admin session-revoke also revokes keys.
	_, st, h2 := developerServer(t)
	adminID := makeAdmin(t, st, "admin77@example.com")
	_ = adminID
	adminToken := login(t, h2, "admin77@example.com")
	userToken, userID := registerUser(t, h2, "victim77@example.com")
	key2, _ := createKey(t, h2, userToken, "read")
	if code, body := doJSON(t, h2, "POST", "/api/v1/admin/users/"+userID+"/revoke-sessions",
		adminToken, nil); code != 200 {
		t.Fatalf("admin revoke-sessions: %d %v", code, body)
	}
	if code, _ := doJSON(t, h2, "GET", "/api/v1/me", key2, nil); code != http.StatusUnauthorized {
		t.Fatalf("key after admin revoke: %d, want 401", code)
	}
	if code, _ := doJSON(t, h2, "GET", "/api/v1/me", userToken, nil); code != http.StatusUnauthorized {
		t.Fatalf("session after admin revoke: %d, want 401", code)
	}
}

// Item 3: suspension on host paths — suspended owner blocks their
// team admin from exec/firewall/SSH/ticket; suspended actor blocked.
func TestHostToolsSuspension(t *testing.T) {
	f := newTeamFixture(t)
	_ = f.st.UpdateUserPlan(f.ownerID, "team")
	ownerToken := login(t, f.h, "owner@example.com")
	adminToken, adminID := f.inviteAndAccept(t, ownerToken, "hostadmin77@example.com", "admin")
	base := "/api/v1/vps/" + f.nodeID + "/host"
	if code, body := doJSON(t, f.h, "PUT", base, ownerToken, map[string]any{"enabled": true}); code != 200 {
		t.Fatalf("enable host tools: %d %v", code, body)
	}
	// Suspend the owner: owner and team admin both blocked everywhere.
	if err := f.st.SetUserSuspended(f.ownerID, true, "test", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, token string
		body                any
	}{
		{"POST", base + "/exec", ownerToken, map[string]any{"command": "id"}},
		{"POST", base + "/exec", adminToken, map[string]any{"command": "id"}},
		{"GET", base + "/firewall", adminToken, nil},
		{"POST", base + "/ssh-keys", adminToken, map[string]any{"public_key": "ssh-ed25519 AAAA x"}},
		{"DELETE", base + "/ssh-keys", adminToken, map[string]any{"fingerprint": "SHA256:x"}},
	} {
		code, body := doJSON(t, f.h, tc.method, tc.path, tc.token, tc.body)
		if code != http.StatusForbidden {
			t.Fatalf("%s %s suspended-owner: %d %v, want 403", tc.method, tc.path, code, body)
		}
		if e, _ := body["error"].(map[string]any); e["code"] != "account_suspended" {
			t.Fatalf("%s %s code: %v", tc.method, tc.path, body)
		}
	}
	if code, body := doJSON(t, f.h, "POST", "/api/v1/ws-ticket", adminToken,
		map[string]any{"purpose": "host-terminal", "server_id": f.nodeID}); code != http.StatusForbidden {
		t.Fatalf("host-terminal ticket suspended-owner: %d %v, want 403", code, body)
	}
	// Unsuspend owner, suspend the admin actor instead.
	if err := f.st.SetUserSuspended(f.ownerID, false, "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetUserSuspended(adminID, true, "test", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if code, _ := doJSON(t, f.h, "POST", base+"/exec", adminToken,
		map[string]any{"command": "id"}); code != http.StatusForbidden {
		t.Fatalf("suspended admin exec: %d, want 403", code)
	}
	// Owner passes the suspension gate (agent offline = 503, not 403).
	if code, _ := doJSON(t, f.h, "POST", base+"/exec", ownerToken,
		map[string]any{"command": "id"}); code != http.StatusServiceUnavailable {
		t.Fatalf("owner exec after unsuspend: %d, want 503 agent_offline", code)
	}
}

// Items 4+5: step-up auth and verified-email gates. Production mode
// makes the email gate active even without SMTP.
func TestStepUpAndVerifiedEmailGates(t *testing.T) {
	s, h := phase5Server(t, func(cfg *config.Config) {
		cfg.AppEnv = "production"
		cfg.SecretEncryptionKey = "0123456789abcdef0123456789abcdef"
	})
	token, userID := registerUser(t, h, "gates77@example.com")
	nodeID := auth.NewID()
	if err := s.store.CreateNode(store.Node{ID: nodeID, OwnerID: userID, Name: "vps",
		Status: store.NodeStatusOffline, AgentTokenHash: "x", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	errCode := func(body map[string]any) string {
		e, _ := body["error"].(map[string]any)
		c, _ := e["code"].(string)
		return c
	}
	// Unverified: all four gated actions refuse email_not_verified.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/api-keys", map[string]any{"name": "k", "password": "password123"}},
		{"POST", "/api/v1/nodes/join-token", map[string]any{"name": "vps"}},
		{"POST", "/api/v1/team/invites", map[string]any{"email": "m@example.com", "role": "member"}},
		{"PUT", "/api/v1/vps/" + nodeID + "/host", map[string]any{"enabled": true}},
	} {
		code, body := doJSON(t, h, tc.method, tc.path, token, tc.body)
		if code != http.StatusForbidden || errCode(body) != "email_not_verified" {
			t.Fatalf("unverified %s %s: %d %v, want 403 email_not_verified", tc.method, tc.path, code, body)
		}
	}
	_ = s.store.UpdateUserPlan(userID, "team")
	if err := s.store.SetUserEmailVerified(userID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// Verified now: join-token + host enable pass.
	if code, body := doJSON(t, h, "POST", "/api/v1/nodes/join-token", token,
		map[string]any{"name": "vps"}); code != http.StatusCreated {
		t.Fatalf("join-token verified: %d %v", code, body)
	}
	if code, body := doJSON(t, h, "PUT", "/api/v1/vps/"+nodeID+"/host", token,
		map[string]any{"enabled": true}); code != 200 {
		t.Fatalf("host enable verified: %d %v", code, body)
	}
	// Step-up: API-key create without/wrong password, then correct.
	for _, body := range []map[string]any{
		{"name": "k"}, {"name": "k", "password": "wrong-password1"},
	} {
		code, resp := doJSON(t, h, "POST", "/api/v1/api-keys", token, body)
		if code != http.StatusForbidden || errCode(resp) != "step_up_required" {
			t.Fatalf("api-key step-up %v: %d %v", body, code, resp)
		}
	}
	if code, resp := doJSON(t, h, "POST", "/api/v1/api-keys", token,
		map[string]any{"name": "k", "password": "password123"}); code != http.StatusCreated {
		t.Fatalf("api-key with password: %d %v", code, resp)
	}
	// Team invite: member needs no step-up, admin does.
	if code, resp := doJSON(t, h, "POST", "/api/v1/team/invites", token,
		map[string]any{"email": "m@example.com", "role": "member"}); code != http.StatusCreated {
		t.Fatalf("member invite: %d %v", code, resp)
	}
	code, resp := doJSON(t, h, "POST", "/api/v1/team/invites", token,
		map[string]any{"email": "a@example.com", "role": "admin"})
	if code != http.StatusForbidden || errCode(resp) != "step_up_required" {
		t.Fatalf("admin invite no step-up: %d %v", code, resp)
	}
	if code, resp := doJSON(t, h, "POST", "/api/v1/team/invites", token,
		map[string]any{"email": "a@example.com", "role": "admin", "password": "password123"}); code != http.StatusCreated {
		t.Fatalf("admin invite with password: %d %v", code, resp)
	}
	// 2FA enroll/disable step-up.
	code, resp = doJSON(t, h, "POST", "/api/v1/auth/2fa/enroll", token, nil)
	if code != http.StatusForbidden || errCode(resp) != "step_up_required" {
		t.Fatalf("enroll no step-up: %d %v", code, resp)
	}
	code, resp = doJSON(t, h, "POST", "/api/v1/auth/2fa/enroll", token,
		map[string]any{"password": "password123"})
	if code != 200 {
		t.Fatalf("enroll with password: %d %v", code, resp)
	}
	secret, _ := resp["secret"].(string)
	good, err := auth.TOTPCode(secret, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if code, resp := doJSON(t, h, "POST", "/api/v1/auth/2fa/verify", token,
		map[string]any{"code": good}); code != 200 {
		t.Fatalf("verify 2fa: %d %v", code, resp)
	}
	// With 2FA on, password alone is not enough for an API key.
	code, resp = doJSON(t, h, "POST", "/api/v1/api-keys", token,
		map[string]any{"name": "k2", "password": "password123"})
	if code != http.StatusForbidden || errCode(resp) != "step_up_required" {
		t.Fatalf("api-key password-only with 2FA: %d %v", code, resp)
	}
	if code, resp := doJSON(t, h, "POST", "/api/v1/api-keys", token,
		map[string]any{"name": "k2", "password": "password123", "totp_code": good}); code != http.StatusCreated {
		t.Fatalf("api-key password+totp: %d %v", code, resp)
	}
	// Disable: wrong password -> step_up_required; correct + fresh
	// code (next step, current was claimed by the api-key step-up).
	code, resp = doJSON(t, h, "POST", "/api/v1/auth/2fa/disable", token,
		map[string]any{"password": "wrong-password1", "code": good})
	if code != http.StatusForbidden || errCode(resp) != "step_up_required" {
		t.Fatalf("disable wrong password: %d %v", code, resp)
	}
	next, err := auth.TOTPCode(secret, time.Now().UTC().Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if code, resp := doJSON(t, h, "POST", "/api/v1/auth/2fa/disable", token,
		map[string]any{"password": "password123", "code": next}); code != 200 {
		t.Fatalf("disable correct: %d %v", code, resp)
	}
}

// Item 6: CSRF Origin/Referer check for cookie-authenticated
// mutations; Bearer/API-key and safe methods exempt.
func TestCSRFOriginCheck(t *testing.T) {
	_, _, h := developerServer(t) // WEB_ORIGIN/PANEL http://localhost:3000
	token, _ := registerUser(t, h, "csrf77@example.com")
	do := func(method, path string, cookie bool, headers map[string]string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"subject":"x","body":"y"}`))
		req.Header.Set("Content-Type", "application/json")
		if cookie {
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	// Cross-origin cookie POST refused (Origin and Referer forms).
	if code := do("POST", "/api/v1/tickets", true, map[string]string{"Origin": "https://evil.example"}); code != http.StatusForbidden {
		t.Fatalf("evil Origin cookie POST: %d, want 403", code)
	}
	if code := do("POST", "/api/v1/tickets", true, map[string]string{"Referer": "https://evil.example/form"}); code != http.StatusForbidden {
		t.Fatalf("evil Referer cookie POST: %d, want 403", code)
	}
	// Allowlisted panel origin and same-host origin pass.
	if code := do("POST", "/api/v1/tickets", true, map[string]string{"Origin": "http://localhost:3000"}); code == http.StatusForbidden {
		t.Fatalf("panel Origin cookie POST: %d, want pass", code)
	}
	if code := do("POST", "/api/v1/tickets", true, map[string]string{"Origin": "http://example.com"}); code == http.StatusForbidden {
		t.Fatalf("same-host Origin cookie POST: %d, want pass", code)
	}
	// No Origin/Referer (non-browser) passes; Bearer is exempt even
	// with a foreign Origin; GET is exempt.
	if code := do("POST", "/api/v1/tickets", true, nil); code == http.StatusForbidden {
		t.Fatalf("no-origin cookie POST: %d, want pass", code)
	}
	if code := do("POST", "/api/v1/tickets", false, map[string]string{
		"Authorization": "Bearer " + token, "Origin": "https://evil.example"}); code == http.StatusForbidden {
		t.Fatalf("bearer POST evil Origin: %d, want pass (exempt)", code)
	}
	if code := do("GET", "/api/v1/me", true, map[string]string{"Origin": "https://evil.example"}); code != 200 {
		t.Fatalf("cookie GET evil Origin: %d, want 200", code)
	}
}

// Item 7: per-email forgot-password cooldown — a repeat request
// inside 60s sends nothing and does not invalidate the fresh token.
func TestForgotPasswordCooldown(t *testing.T) {
	_, h, logs := passwordServer(t, nil)
	registerUser(t, h, "cool77@example.com")
	for i := 0; i < 3; i++ {
		code, body := doJSON(t, h, "POST", "/api/v1/auth/forgot-password", "",
			map[string]any{"email": "cool77@example.com"})
		if code != 200 || body["ok"] != true {
			t.Fatalf("forgot %d: %d %v (generic 200 always)", i, code, body)
		}
	}
	tokens := waitResetTokens(t, logs, 1)
	// Give any erroneous extra sends a chance to land, then assert
	// exactly one link was produced and it still works.
	time.Sleep(150 * time.Millisecond)
	if got := resetLinkRe.FindAllString(logs.String(), -1); len(got) != 1 {
		t.Fatalf("reset links = %d, want 1 (cooldown)", len(got))
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/auth/reset-password", "",
		map[string]any{"token": tokens[0], "password": "NewPassword456"}); code != 200 {
		t.Fatalf("first token after repeat requests: %d %v, want 200 (not invalidated)", code, body)
	}
}

// Item 8: API keys (read and write) cannot read decrypted env in app
// detail/list and cannot download backups.
func TestAPIKeyEnvRedactionAndBackupDownloadBlocked(t *testing.T) {
	f := newTeamFixture(t) // app env SECRETISH=value
	ownerToken := login(t, f.h, "owner@example.com")
	// Session sees the real value.
	code, body := doJSON(t, f.h, "GET", "/api/v1/apps/"+f.appID, ownerToken, nil)
	if code != 200 || !strings.Contains(body["app"].(map[string]any)["env"].(map[string]any)["SECRETISH"].(string), "value") {
		t.Fatalf("session app detail env: %d %v", code, body)
	}
	for _, scopes := range []string{"read", "write"} {
		key, _ := createKey(t, f.h, ownerToken, scopes)
		code, body := doJSON(t, f.h, "GET", "/api/v1/apps/"+f.appID, key, nil)
		if code != 200 {
			t.Fatalf("%s key app detail: %d %v", scopes, code, body)
		}
		env := body["app"].(map[string]any)["env"].(map[string]any)
		if env["SECRETISH"] == "value" || env["SECRETISH"] == "" {
			t.Fatalf("%s key env not masked: %v", scopes, env)
		}
		code, body = doJSON(t, f.h, "GET", "/api/v1/apps", key, nil)
		if code != 200 || strings.Contains(body["apps"].([]any)[0].(map[string]any)["env"].(map[string]any)["SECRETISH"].(string), "value") {
			t.Fatalf("%s key app list env leaked: %d %v", scopes, code, body)
		}
		if code, _ := doJSON(t, f.h, "GET",
			"/api/v1/apps/"+f.appID+"/backups/some-backup/download", key, nil); code != http.StatusForbidden {
			t.Fatalf("%s key backup download: %d, want 403", scopes, code)
		}
	}
}

// Item 9 (#80): per-value secret migration, legacy plaintext refused
// in production, SMTP/S3 stored secrets cleared on target change.
func TestSecretMigrationPerValueAndLegacyProdRefusal(t *testing.T) {
	s, _ := phase5Server(t, func(cfg *config.Config) {
		cfg.SecretEncryptionKey = "0123456789abcdef0123456789abcdef"
	})
	alreadyEnc, err := s.encryptSecret("already-encrypted")
	if err != nil {
		t.Fatal(err)
	}
	plainStored := "plain:" + base64.StdEncoding.EncodeToString([]byte("was-plain"))
	if err := s.store.CreateServer(store.Server{
		ID: auth.NewID(), OwnerID: "u1", NodeID: "n1", Name: "mixed",
		Status: store.ServerStatusOnline,
		Secrets: map[string]string{
			"enc": alreadyEnc, "plain": plainStored, "legacy": "legacy-plain", "empty": "",
		},
		Env: map[string]string{"A": "env-legacy", "B": alreadyEnc},
	}); err != nil {
		t.Fatal(err)
	}
	if n := s.MigratePlaintextSecrets(); n != 1 {
		t.Fatalf("migrated %d rows, want 1", n)
	}
	srv := s.store.ListAllServers()[0]
	if srv.Secrets["enc"] != alreadyEnc {
		t.Fatalf("enc:v1: value was re-encrypted (double-encrypt): %q", srv.Secrets["enc"])
	}
	for k, want := range map[string]string{
		"enc": "already-encrypted", "plain": "was-plain", "legacy": "legacy-plain",
	} {
		if !strings.HasPrefix(srv.Secrets[k], "enc:v1:") {
			t.Fatalf("secret %s not migrated: %q", k, srv.Secrets[k])
		}
		if got := s.decryptSecretsMap(srv.Secrets)[k]; got != want {
			t.Fatalf("secret %s decrypts to %q, want %q", k, got, want)
		}
	}
	if srv.Env["B"] != alreadyEnc || !strings.HasPrefix(srv.Env["A"], "enc:v1:") {
		t.Fatalf("env migration wrong: %v", srv.Env)
	}
	if n := s.MigratePlaintextSecrets(); n != 0 {
		t.Fatalf("second sweep migrated %d, want 0", n)
	}
	// Production: legacy unprefixed plaintext is refused, and the map
	// decryptor blanks it instead of passing it through.
	prod, _ := phase5Server(t, func(cfg *config.Config) {
		cfg.AppEnv = "production"
		cfg.SecretEncryptionKey = "0123456789abcdef0123456789abcdef"
	})
	if got, err := prod.decryptSecret("legacy-plain"); err == nil || got != "" {
		t.Fatalf("prod decrypt legacy plaintext: %q, %v — want error", got, err)
	}
	if got := prod.decryptSecretsMap(map[string]string{"k": "legacy-plain"})["k"]; got != "" {
		t.Fatalf("prod decryptSecretsMap leaked legacy plaintext: %q", got)
	}
	// Development still passes legacy plaintext through (pre-migration).
	dev, _ := phase5Server(t, nil)
	if got, err := dev.decryptSecret("legacy-plain"); err != nil || got != "legacy-plain" {
		t.Fatalf("dev decrypt legacy: %q, %v", got, err)
	}
}

func TestStoredSecretsClearedOnTargetChange(t *testing.T) {
	// SMTP: password kept on same host/user, cleared on change.
	_, st, h := developerServer(t)
	_ = makeAdmin(t, st, "smtpadmin77@example.com")
	adminTok := login(t, h, "smtpadmin77@example.com")
	put := func(body map[string]any) map[string]any {
		code, resp := doJSON(t, h, "PUT", "/api/v1/admin/smtp", adminTok, body)
		if code != 200 {
			t.Fatalf("put smtp %v: %d %v", body, code, resp)
		}
		return resp
	}
	if body := put(map[string]any{"host": "smtp-a.example", "port": 587,
		"user": "u@example.com", "password": "secret-a"}); body["password_set"] != true {
		t.Fatalf("initial smtp: %v", body)
	}
	if body := put(map[string]any{"host": "smtp-a.example", "port": 587,
		"user": "u@example.com"}); body["password_set"] != true {
		t.Fatalf("same host/user re-save lost password: %v", body)
	}
	if body := put(map[string]any{"host": "smtp-b.example", "port": 587,
		"user": "u@example.com"}); body["password_set"] != false {
		t.Fatalf("host change kept stored password: %v", body)
	}
	if body := put(map[string]any{"host": "smtp-b.example", "port": 587,
		"user": "u@example.com", "password": "secret-b"}); body["password_set"] != true {
		t.Fatalf("new password not stored: %v", body)
	}
	if body := put(map[string]any{"host": "smtp-b.example", "port": 587,
		"user": "other@example.com"}); body["password_set"] != false {
		t.Fatalf("user change kept stored password: %v", body)
	}

	// S3: secret kept on same endpoint, cleared on endpoint change.
	token, userID := registerUser(t, h, "s3-77@example.com")
	putStorage := func(body map[string]any) {
		if code, resp := doJSON(t, h, "PUT", "/api/v1/settings/storage", token, body); code != 200 {
			t.Fatalf("put storage %v: %d %v", body, code, resp)
		}
	}
	secretSet := func() bool {
		v, _ := st.StorageSettingsByOwner(userID)
		return v.S3SecretKeyEnc != ""
	}
	putStorage(map[string]any{"s3_endpoint": "https://s3-a.example", "s3_bucket": "bucket-a",
		"s3_access_key": "ak", "s3_secret_key": "sk-a"})
	if !secretSet() {
		t.Fatal("s3 secret not stored")
	}
	putStorage(map[string]any{"s3_endpoint": "https://s3-a.example/", "s3_bucket": "bucket-b",
		"s3_access_key": "ak"})
	if !secretSet() {
		t.Fatal("same-endpoint re-save lost s3 secret")
	}
	putStorage(map[string]any{"s3_endpoint": "https://s3-b.example", "s3_bucket": "bucket-b",
		"s3_access_key": "ak"})
	if secretSet() {
		t.Fatal("endpoint change kept stored s3 secret")
	}
}
