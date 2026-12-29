package httpapi

// Audit #7: password reset + change-password.

import (
	"bytes"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var resetLinkRe = regexp.MustCompile(`reset-password\?token=([A-Za-z0-9_-]+)`)

// passwordServer builds a server whose log is captured (dev reset links
// are logged when SMTP is unset, like verification links).
func passwordServer(t *testing.T, mutate func(*config.Config)) (*Server, http.Handler, *syncBuffer) {
	t.Helper()
	cfg := config.Config{
		Port: "8080", WebOrigin: "http://localhost:3000",
		SessionTTL: time.Hour, JoinTokenTTL: 30 * time.Minute,
		PanelPublicURL: "https://zone.example.com",
		APIPublicURL:   "https://zone.example.com",
	}
	if mutate != nil {
		mutate(&cfg)
	}
	logs := &syncBuffer{}
	s := New(cfg, store.NewMemoryStore(), log.New(logs, "", 0))
	return s, s.Handler(), logs
}

// waitResetTokens polls the captured log until n reset links appeared
// (delivery is async) and returns their tokens in order.
func waitResetTokens(t *testing.T, logs *syncBuffer, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		matches := resetLinkRe.FindAllStringSubmatch(logs.String(), -1)
		if len(matches) >= n {
			out := make([]string, len(matches))
			for i, m := range matches {
				out[i] = m[1]
			}
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d reset links logged, want %d; log:\n%s", len(matches), n, logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestForgotResetPasswordFlow(t *testing.T) {
	s, h, logs := passwordServer(t, nil)
	token := registerPhase5(t, h, "reset@example.com")
	// A second live session that the reset must also revoke.
	code, body := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "reset@example.com", "password": "password123",
	})
	if code != http.StatusOK {
		t.Fatalf("second login: %d %v", code, body)
	}
	secondToken, _ := body["token"].(string)

	// Enumeration-safe: unknown, malformed and known emails all get the
	// identical generic 200.
	var wantBody map[string]any
	for _, email := range []string{"nobody@example.com", "not-an-email", "reset@example.com"} {
		code, body := doJSON(t, h, "POST", "/api/v1/auth/forgot-password", "",
			map[string]any{"email": email})
		if code != http.StatusOK || body["ok"] != true {
			t.Fatalf("forgot %s: %d %v", email, code, body)
		}
		if wantBody == nil {
			wantBody = body
		} else if body["message"] != wantBody["message"] {
			t.Fatalf("forgot %s message differs: %v vs %v", email, body, wantBody)
		}
	}
	tokens := waitResetTokens(t, logs, 1)
	if len(tokens) != 1 {
		t.Fatalf("reset links logged = %d, want exactly 1 (known email only)", len(tokens))
	}

	// A second request supersedes the first link (after the #77
	// per-email cooldown; expire it directly instead of sleeping).
	s.forgotMu.Lock()
	delete(s.forgotLast, "reset@example.com")
	s.forgotMu.Unlock()
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/forgot-password", "",
		map[string]any{"email": "reset@example.com"}); code != http.StatusOK {
		t.Fatalf("second forgot: %d", code)
	}
	tokens = waitResetTokens(t, logs, 2)
	oldToken, newToken := tokens[0], tokens[1]
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/reset-password", "",
		map[string]any{"token": oldToken, "password": "NewPassword456"}); code != http.StatusBadRequest {
		t.Fatalf("superseded reset token: %d, want 400", code)
	}
	// Weak password is rejected without burning the token.
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/reset-password", "",
		map[string]any{"token": newToken, "password": "short1"}); code != http.StatusBadRequest {
		t.Fatalf("weak reset password: %d, want 400", code)
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/auth/reset-password", "",
		map[string]any{"token": newToken, "password": "NewPassword456"}); code != http.StatusOK {
		t.Fatalf("reset: %d %v", code, body)
	}
	// Single-use.
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/reset-password", "",
		map[string]any{"token": newToken, "password": "AnotherPass789"}); code != http.StatusBadRequest {
		t.Fatalf("reset token reuse: %d, want 400", code)
	}
	// ALL sessions revoked, old password dead, new password works.
	for _, sess := range []string{token, secondToken} {
		if code, _ := doJSON(t, h, "GET", "/api/v1/me", sess, nil); code != http.StatusUnauthorized {
			t.Fatalf("session survived reset: %d, want 401", code)
		}
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "reset@example.com", "password": "password123",
	}); code != http.StatusUnauthorized {
		t.Fatalf("old password login after reset: %d, want 401", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "reset@example.com", "password": "NewPassword456",
	}); code != http.StatusOK {
		t.Fatalf("new password login after reset: %d, want 200", code)
	}
	found := false
	for _, e := range s.store.AuditEntries() {
		if e.Action == "auth.password_reset" {
			found = true
		}
	}
	if !found {
		t.Fatal("auth.password_reset audit entry missing")
	}
}

func TestResetPasswordExpiredAndInvalidTokens(t *testing.T) {
	s, h, _ := passwordServer(t, nil)
	registerPhase5(t, h, "expiry@example.com")
	user, _ := s.store.UserByEmail("expiry@example.com")
	raw := "expired-reset-token-value"
	now := time.Now().UTC()
	if err := s.store.CreateAuthToken(store.AuthToken{
		ID: auth.NewID(), UserID: user.ID, Kind: passwordResetKind,
		TokenHash: auth.HashToken(raw), ExpiresAt: now.Add(-time.Minute),
		CreatedAt: now.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{raw, "totally-unknown-token", ""} {
		if code, body := doJSON(t, h, "POST", "/api/v1/auth/reset-password", "",
			map[string]any{"token": tok, "password": "NewPassword456"}); code != http.StatusBadRequest {
			t.Fatalf("reset with token %q: %d %v, want 400", tok, code, body)
		}
	}
	// An email-verify token cannot be used as a reset token.
	verifyRaw := "verify-token-value"
	if err := s.store.CreateAuthToken(store.AuthToken{
		ID: auth.NewID(), UserID: user.ID, Kind: "email_verify",
		TokenHash: auth.HashToken(verifyRaw), ExpiresAt: now.Add(time.Hour),
		CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/reset-password", "",
		map[string]any{"token": verifyRaw, "password": "NewPassword456"}); code != http.StatusBadRequest {
		t.Fatalf("email_verify token used for reset: %d, want 400", code)
	}
}

func TestChangePasswordFlow(t *testing.T) {
	s, h, _ := passwordServer(t, nil)
	token := registerPhase5(t, h, "change@example.com")
	_, body := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "change@example.com", "password": "password123",
	})
	otherToken, _ := body["token"].(string)

	// Unauthenticated, wrong current, weak new, same-as-current.
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/change-password", "",
		map[string]any{"current_password": "password123", "new_password": "NewPassword456"}); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated change: %d, want 401", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/change-password", token,
		map[string]any{"current_password": "wrong-password1", "new_password": "NewPassword456"}); code != http.StatusUnauthorized {
		t.Fatalf("wrong current: %d, want 401", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/change-password", token,
		map[string]any{"current_password": "password123", "new_password": "short1"}); code != http.StatusBadRequest {
		t.Fatalf("weak new: %d, want 400", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/change-password", token,
		map[string]any{"current_password": "password123", "new_password": "password123"}); code != http.StatusBadRequest {
		t.Fatalf("same password: %d, want 400", code)
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/auth/change-password", token,
		map[string]any{"current_password": "password123", "new_password": "NewPassword456"}); code != http.StatusOK {
		t.Fatalf("change: %d %v", code, body)
	}
	// Current session survives; the other session is revoked.
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", token, nil); code != http.StatusOK {
		t.Fatalf("current session after change: %d, want 200", code)
	}
	if code, _ := doJSON(t, h, "GET", "/api/v1/me", otherToken, nil); code != http.StatusUnauthorized {
		t.Fatalf("other session after change: %d, want 401", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "change@example.com", "password": "password123",
	}); code != http.StatusUnauthorized {
		t.Fatalf("old password after change: %d, want 401", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": "change@example.com", "password": "NewPassword456",
	}); code != http.StatusOK {
		t.Fatalf("new password after change: %d, want 200", code)
	}
	found := false
	for _, e := range s.store.AuditEntries() {
		if e.Action == "auth.password_changed" {
			found = true
		}
	}
	if !found {
		t.Fatal("auth.password_changed audit entry missing")
	}
}

func TestChangePasswordRequiresTOTPWhenEnabled(t *testing.T) {
	_, h, _ := passwordServer(t, func(cfg *config.Config) {
		cfg.SecretEncryptionKey = "0123456789abcdef0123456789abcdef"
	})
	token := registerPhase5(t, h, "totp-change@example.com")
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
		t.Fatalf("verify 2fa: %d %v", code, body)
	}

	// No code -> totp_required; wrong code -> invalid_totp.
	code, body = doJSON(t, h, "POST", "/api/v1/auth/change-password", token,
		map[string]any{"current_password": "password123", "new_password": "NewPassword456"})
	if code != http.StatusUnauthorized || !strings.Contains(body["error"].(map[string]any)["code"].(string), "totp_required") {
		t.Fatalf("change without TOTP: %d %v, want 401 totp_required", code, body)
	}
	code, body = doJSON(t, h, "POST", "/api/v1/auth/change-password", token,
		map[string]any{"current_password": "password123", "new_password": "NewPassword456", "totp_code": "000000"})
	if code != http.StatusUnauthorized {
		// 000000 could theoretically be the live code; only fail hard
		// when it is not.
		if live, _ := auth.TOTPCode(secret, time.Now().UTC()); live != "000000" {
			t.Fatalf("change with wrong TOTP: %d %v, want 401", code, body)
		}
		return
	}
	good, err = auth.TOTPCode(secret, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/auth/change-password", token,
		map[string]any{"current_password": "password123", "new_password": "NewPassword456", "totp_code": good}); code != http.StatusOK {
		t.Fatalf("change with TOTP: %d %v", code, body)
	}
}

func TestForgotPasswordRateLimited(t *testing.T) {
	_, h, _ := passwordServer(t, func(cfg *config.Config) {
		cfg.RateLimitAuthPerMinute = 3
	})
	registerPhase5(t, h, "limited@example.com") // 1 auth-bucket hit
	for i := 0; i < 2; i++ {
		if code, _ := doJSON(t, h, "POST", "/api/v1/auth/forgot-password", "",
			map[string]any{"email": "limited@example.com"}); code != http.StatusOK {
			t.Fatalf("forgot %d: %d, want 200", i, code)
		}
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/auth/forgot-password", "",
		map[string]any{"email": "limited@example.com"}); code != http.StatusTooManyRequests {
		t.Fatalf("forgot over limit: %d, want 429", code)
	}
}
