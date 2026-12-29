package httpapi

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func phase5Server(t *testing.T, mutate func(*config.Config)) (*Server, http.Handler) {
	t.Helper()
	cfg := config.Config{
		Port:           "8080",
		WebOrigin:      "http://localhost:3000",
		SessionTTL:     time.Hour,
		JoinTokenTTL:   30 * time.Minute,
		PanelPublicURL: "https://zone.example.com",
		APIPublicURL:   "https://zone.example.com",
	}
	if mutate != nil {
		mutate(&cfg)
	}
	s := New(cfg, store.NewMemoryStore(), log.New(io.Discard, "", 0))
	return s, s.Handler()
}

// The embedded install script must stay byte-identical to the repo copy.
func TestInstallScriptInSync(t *testing.T) {
	onDisk, err := os.ReadFile("../../../../scripts/install-agent.sh")
	if err != nil {
		t.Fatalf("read repo install script: %v", err)
	}
	if string(onDisk) != installAgentScript {
		t.Fatal("embedded install-agent.sh differs from scripts/install-agent.sh; copy it over")
	}
}

func TestInstallScriptServedWithPanelURL(t *testing.T) {
	_, h := phase5Server(t, nil)
	req := httptest.NewRequest("GET", "/install-agent.sh", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("install script: got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "https://zone.example.com") {
		t.Fatal("panel URL not templated into install script")
	}
	// Exactly one placeholder must remain: the literal comparison that
	// detects an untemplated script. Replacing it too made the served
	// script reject its own panel URL (found in real-VPS acceptance).
	if strings.Count(body, "__OZ_PANEL_URL__") != 1 {
		t.Fatal("served install script must keep exactly the placeholder comparison")
	}
	if strings.Contains(body, `= "https://zone.example.com"`) {
		t.Fatal("panel URL templated into placeholder comparison")
	}
	if !strings.Contains(body, "zone-agent.service") {
		t.Fatal("systemd unit missing from install script")
	}
}

func registerPhase5(t *testing.T, h http.Handler, email string) string {
	t.Helper()
	code, body := doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": email, "password": "password123", "name": "Phase Five",
	})
	if code != http.StatusCreated {
		t.Fatalf("register %s: %d %v", email, code, body)
	}
	token, _ := body["token"].(string)
	return token
}

func TestPasswordPolicy(t *testing.T) {
	_, h := phase5Server(t, nil)
	for _, pw := range []string{"short1", "onlyletterslong", "12345678901"} {
		code, _ := doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
			"email": "policy@example.com", "password": pw, "name": "P",
		})
		if code != http.StatusBadRequest {
			t.Fatalf("weak password %q: got %d, want 400", pw, code)
		}
	}
}

func TestTwoFactorEnrollLoginAndRecovery(t *testing.T) {
	_, h := phase5Server(t, func(cfg *config.Config) { cfg.SecretEncryptionKey = "test-key" })
	token := registerPhase5(t, h, "totp@example.com")

	code, body := doJSON(t, h, "POST", "/api/v1/auth/2fa/enroll", token, map[string]any{"password": "password123"})
	if code != http.StatusOK {
		t.Fatalf("enroll: %d %v", code, body)
	}
	secret, _ := body["secret"].(string)
	if secret == "" || body["otpauth_url"] == "" {
		t.Fatalf("enroll missing secret/otpauth: %v", body)
	}
	// Wrong code cannot enable.
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/2fa/verify", token, map[string]any{"code": "000000"})
	if code != http.StatusUnauthorized {
		t.Fatalf("verify wrong code: %d", code)
	}
	good, err := auth.TOTPCode(secret, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	code, body = doJSON(t, h, "POST", "/api/v1/auth/2fa/verify", token, map[string]any{"code": good})
	if code != http.StatusOK {
		t.Fatalf("verify: %d %v", code, body)
	}
	recovery, _ := body["recovery_codes"].([]any)
	if len(recovery) != 8 {
		t.Fatalf("recovery codes: %v", body)
	}

	// Login without code -> totp_required; with code -> ok.
	code, body = doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "totp@example.com", "password": "password123",
	})
	if code != http.StatusUnauthorized {
		t.Fatalf("login without totp: %d %v", code, body)
	}
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "totp_required" {
		t.Fatalf("login without totp code: %v", body)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "totp@example.com", "password": "password123", "totp_code": good,
	})
	if code != http.StatusOK {
		t.Fatalf("login with totp: %d", code)
	}
	// Recovery code works once, then is consumed.
	rc, _ := recovery[0].(string)
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "totp@example.com", "password": "password123", "recovery_code": rc,
	})
	if code != http.StatusOK {
		t.Fatalf("login with recovery: %d", code)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "totp@example.com", "password": "password123", "recovery_code": rc,
	})
	if code != http.StatusUnauthorized {
		t.Fatalf("recovery reuse: %d", code)
	}
	// Disable requires password + a fresh code: `good` was already
	// claimed by the login above (audit #69 replay prevention), so
	// use the next step's code (still inside the ±1 window).
	nextCode, err := auth.TOTPCode(secret, time.Now().UTC().Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/2fa/disable", token, map[string]any{
		"password": "password123", "code": nextCode,
	})
	if code != http.StatusOK {
		t.Fatalf("disable: %d", code)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "totp@example.com", "password": "password123",
	})
	if code != http.StatusOK {
		t.Fatalf("login after disable: %d", code)
	}
}

func TestEmailVerificationFlow(t *testing.T) {
	s, h := phase5Server(t, nil)
	token := registerPhase5(t, h, "verify@example.com")
	code, body := doJSON(t, h, "GET", "/api/v1/me", token, nil)
	if code != http.StatusOK {
		t.Fatalf("me: %d", code)
	}
	if user, _ := body["user"].(map[string]any); user["email_verified"] != false {
		t.Fatalf("expected unverified: %v", body)
	}
	// Pull the token the way the mail link would carry it: create one
	// directly (the register-time token plaintext only exists in email).
	user, _ := s.store.UserByEmail("verify@example.com")
	raw := "test-verify-token"
	if err := s.store.CreateAuthToken(store.AuthToken{
		ID: auth.NewID(), UserID: user.ID, Kind: "email_verify",
		TokenHash: auth.HashToken(raw), ExpiresAt: time.Now().Add(time.Hour),
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/verify-email", "", map[string]any{"token": raw})
	if code != http.StatusOK {
		t.Fatalf("verify-email: %d", code)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/auth/verify-email", "", map[string]any{"token": raw})
	if code != http.StatusBadRequest {
		t.Fatalf("verify-email reuse: %d", code)
	}
	_, body = doJSON(t, h, "GET", "/api/v1/me", token, nil)
	if user, _ := body["user"].(map[string]any); user["email_verified"] != true {
		t.Fatalf("expected verified: %v", body)
	}
}

func TestSessionsListAndRevoke(t *testing.T) {
	_, h := phase5Server(t, nil)
	token := registerPhase5(t, h, "sessions@example.com")
	// Second login = second session.
	code, body := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "sessions@example.com", "password": "password123",
	})
	if code != http.StatusOK {
		t.Fatalf("login: %d", code)
	}
	second, _ := body["token"].(string)

	code, body = doJSON(t, h, "GET", "/api/v1/auth/sessions", token, nil)
	if code != http.StatusOK {
		t.Fatalf("sessions: %d %v", code, body)
	}
	sessions, _ := body["sessions"].([]any)
	if len(sessions) != 2 {
		t.Fatalf("want 2 sessions, got %v", body)
	}
	var otherID string
	for _, raw := range sessions {
		sess, _ := raw.(map[string]any)
		if sess["current"] != true {
			otherID, _ = sess["id"].(string)
		}
	}
	code, _ = doJSON(t, h, "DELETE", "/api/v1/auth/sessions/"+otherID, token, nil)
	if code != http.StatusOK {
		t.Fatalf("revoke: %d", code)
	}
	code, _ = doJSON(t, h, "GET", "/api/v1/me", second, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("revoked session still works: %d", code)
	}
}

func TestAppSecretsEncryptedAndPlaintextMigration(t *testing.T) {
	s, _ := phase5Server(t, func(cfg *config.Config) { cfg.SecretEncryptionKey = "test-key" })
	enc, err := s.encryptSecretsMap(map[string]string{"db_password": "hunter2-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc["db_password"], "enc:v1:") || strings.Contains(enc["db_password"], "hunter2") {
		t.Fatalf("secret not encrypted: %v", enc)
	}
	if got := s.decryptSecretsMap(enc)["db_password"]; got != "hunter2-secret" {
		t.Fatalf("round-trip: %q", got)
	}
	// Legacy plaintext row gets re-encrypted by the startup sweep.
	if err := s.store.CreateServer(store.Server{
		ID: auth.NewID(), OwnerID: "u1", NodeID: "n1", Name: "legacy",
		Status: store.ServerStatusOnline, Secrets: map[string]string{"db_password": "legacy-plain"},
	}); err != nil {
		t.Fatal(err)
	}
	if n := s.MigratePlaintextSecrets(); n != 1 {
		t.Fatalf("migrated %d rows, want 1", n)
	}
	for _, srv := range s.store.ListAllServers() {
		if !strings.HasPrefix(srv.Secrets["db_password"], "enc:v1:") {
			t.Fatalf("legacy secret still plaintext: %v", srv.Secrets)
		}
		if got := s.decryptSecretsMap(srv.Secrets)["db_password"]; got != "legacy-plain" {
			t.Fatalf("migrated secret decrypts to %q", got)
		}
	}
	// Second sweep is a no-op.
	if n := s.MigratePlaintextSecrets(); n != 0 {
		t.Fatalf("second sweep migrated %d", n)
	}
}

func TestRateLimitAuth(t *testing.T) {
	_, h := phase5Server(t, func(cfg *config.Config) { cfg.RateLimitAuthPerMinute = 3 })
	for i := 0; i < 3; i++ {
		code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
			"email": "nobody@example.com", "password": "password123",
		})
		if code == http.StatusTooManyRequests {
			t.Fatalf("request %d limited too early", i)
		}
	}
	code, body := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "nobody@example.com", "password": "password123",
	})
	if code != http.StatusTooManyRequests {
		t.Fatalf("4th login: got %d %v, want 429", code, body)
	}
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "rate_limited" {
		t.Fatalf("429 body: %v", body)
	}
}

func TestSecurityHeadersAndHealth(t *testing.T) {
	_, h := phase5Server(t, nil)
	req := httptest.NewRequest("GET", "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz: %d %s", rec.Code, rec.Body.String())
	}
	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Fatalf("header %s = %q, want %q", header, got, want)
		}
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id")
	}
	if !strings.Contains(rec.Body.String(), `"database":"ok"`) {
		t.Fatalf("healthz body: %s", rec.Body.String())
	}
}

// testCA generates a panel CA and returns PEM cert/key.
func testCA(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Omeluvo Zone Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM
}

func TestMTLSIssuanceAndRotation(t *testing.T) {
	certPEM, keyPEM := testCA(t)
	s, h := phase5Server(t, func(cfg *config.Config) {
		cfg.AgentCACertPEM = certPEM
		cfg.AgentCAKeyPEM = keyPEM
	})
	if s.ca == nil {
		t.Fatal("CA not loaded")
	}
	token := registerPhase5(t, h, "mtls@example.com")
	code, body := doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps-1"})
	if code != http.StatusCreated {
		t.Fatalf("join token: %d %v", code, body)
	}
	joinToken, _ := body["join_token"].(string)
	code, body = doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
		"join_token": joinToken, "hostname": "vps1", "os": "ubuntu", "arch": "amd64",
		"agent_version": "test", "capacity": map[string]any{"cpu_cores": 2, "memory_mb": 4096, "disk_mb": 40960},
	})
	if code != http.StatusCreated {
		t.Fatalf("agent register: %d %v", code, body)
	}
	mtls, _ := body["mtls"].(map[string]any)
	if mtls == nil || mtls["cert_pem"] == "" || mtls["key_pem"] == "" {
		t.Fatalf("no mtls material issued: %v", body)
	}
	nodeID, _ := body["node_id"].(string)
	agentToken, _ := body["agent_token"].(string)

	// Issued cert verifies against the CA and is bound to the node.
	block, _ := pem.Decode([]byte(mtls["cert_pem"].(string)))
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(certPEM))
	if _, err := cert.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("issued cert does not verify: %v", err)
	}
	if cert.Subject.CommonName != nodeID {
		t.Fatalf("cert CN %q != node %q", cert.Subject.CommonName, nodeID)
	}
	if node, ok := s.store.NodeByID(nodeID); !ok || node.CertSerial == "" || node.CertExpiresAt == nil {
		t.Fatalf("cert not recorded on node: %+v", node)
	}

	// #63: token-only rotation of a fresh cert is rejected (stolen
	// token must not mint a cert); grace applies once expiring.
	code, _ = doJSON(t, h, "POST", "/api/v1/agent/cert/rotate", agentToken, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("token-only rotate fresh cert: %d, want 401", code)
	}
	if node, ok := s.store.NodeByID(nodeID); ok {
		_ = s.store.UpdateNodeCert(nodeID, node.CertSerial, time.Now().Add(24*time.Hour))
	}
	// Rotation (grace path) issues a fresh serial.
	code, body = doJSON(t, h, "POST", "/api/v1/agent/cert/rotate", agentToken, nil)
	if code != http.StatusOK {
		t.Fatalf("rotate: %d %v", code, body)
	}
	rotated, _ := body["mtls"].(map[string]any)
	if rotated == nil || rotated["serial"] == mtls["serial"] {
		t.Fatalf("rotation did not issue a new cert: %v", body)
	}
	// Bad token cannot rotate.
	code, _ = doJSON(t, h, "POST", "/api/v1/agent/cert/rotate", "bogus", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("rotate with bad token: %d", code)
	}
}

func TestMTLSNotConfigured(t *testing.T) {
	_, h := phase5Server(t, nil)
	token := registerPhase5(t, h, "nomtls@example.com")
	_, body := doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps"})
	code, body := doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
		"join_token": body["join_token"], "hostname": "h", "os": "ubuntu", "arch": "amd64",
		"agent_version": "test", "capacity": map[string]any{"cpu_cores": 1, "memory_mb": 1024, "disk_mb": 10240},
	})
	if code != http.StatusCreated {
		t.Fatalf("register: %d %v", code, body)
	}
	if _, present := body["mtls"]; present {
		t.Fatalf("mtls issued without CA: %v", body)
	}
	agentToken, _ := body["agent_token"].(string)
	code, _ = doJSON(t, h, "POST", "/api/v1/agent/cert/rotate", agentToken, nil)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("rotate without CA: %d, want 503", code)
	}
}
