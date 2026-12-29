package httpapi

// Password reset + change-password (audit #7).
//
// Reset tokens reuse the Phase 5 auth_tokens table with
// kind="password_reset" (hashed, single-use, expiring — no new
// migration needed). Forgot-password is enumeration-safe: the response
// is identical whether or not the account exists, and delivery happens
// off the request path so SMTP latency cannot leak existence either.

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

const (
	passwordResetKind = "password_reset"
	passwordResetTTL  = time.Hour
	// forgotPasswordCooldown is the per-email minimum gap between
	// reset mails (audit #77): repeat requests inside the window get
	// the same generic 200 but send nothing and — crucially — do not
	// invalidate the fresh token from the first request, so mail
	// flooding cannot be used to kill a victim's reset link.
	forgotPasswordCooldown = 60 * time.Second
)

// claimForgotSlot atomically records a forgot-password attempt for
// email and reports whether a reset mail may be sent now. Keyed by
// email whether or not the account exists, so the cooldown itself
// cannot be used to enumerate accounts. In-memory: with multiple API
// replicas the effective cooldown is per replica (same caveat as WS
// tickets); the per-IP auth rate limit still applies globally-ish.
func (s *Server) claimForgotSlot(email string, now time.Time) bool {
	s.forgotMu.Lock()
	defer s.forgotMu.Unlock()
	if s.forgotLast == nil {
		s.forgotLast = map[string]time.Time{}
	}
	if last, ok := s.forgotLast[email]; ok && now.Sub(last) < forgotPasswordCooldown {
		return false
	}
	// Opportunistic prune so the map cannot grow without bound.
	for e, last := range s.forgotLast {
		if now.Sub(last) >= forgotPasswordCooldown {
			delete(s.forgotLast, e)
		}
	}
	s.forgotLast[email] = now
	return true
}

// handleForgotPassword always returns the same generic 200. Rate
// limiting is the auth bucket in ratelimit.go (per IP).
func (s *Server) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	email := normalizeEmail(req.Email)
	if validEmail(email) && s.claimForgotSlot(email, time.Now().UTC()) {
		if user, ok := s.store.UserByEmail(email); ok {
			s.audit(user.ID, "auth.password_reset_requested", email)
			// Off the request path: token creation + SMTP latency
			// must not distinguish existing from unknown emails.
			go s.sendPasswordResetEmail(user)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "If an account exists for that email, a password reset link has been sent.",
	})
}

// sendPasswordResetEmail invalidates older reset tokens, mints a fresh
// hashed single-use token (1h) and delivers the link via SMTP when
// configured. Without SMTP the link is logged in development only (the
// email-verification pattern); in production a reset link must never
// land in logs, so only the misconfiguration is logged there.
func (s *Server) sendPasswordResetEmail(user store.User) {
	now := time.Now().UTC()
	if err := s.store.InvalidateAuthTokens(user.ID, passwordResetKind, now); err != nil {
		s.logger.Printf("invalidate old password reset tokens for %s: %v", user.Email, err)
	}
	token, err := auth.GenerateToken()
	if err != nil {
		return
	}
	if err := s.store.CreateAuthToken(store.AuthToken{
		ID: auth.NewID(), UserID: user.ID, Kind: passwordResetKind,
		TokenHash: auth.HashToken(token), ExpiresAt: now.Add(passwordResetTTL),
		CreatedAt: now,
	}); err != nil {
		s.logger.Printf("password reset token: %v", err)
		return
	}
	link := s.cfg.PanelPublicURL + "/reset-password?token=" + url.QueryEscape(token)
	if !s.smtpConfigured() {
		if s.cfg.IsProduction() {
			s.logger.Printf("password reset requested for %s but SMTP is unset; reset email cannot be sent (configure SMTP in Admin → Settings)", user.Email)
			return
		}
		s.logger.Printf("password reset for %s (SMTP unset, dev link): %s", user.Email, link)
		return
	}
	body := "A password reset was requested for your Omeluvo Zone account.\n\n" +
		"Choose a new password:\n" + link +
		"\n\nThe link expires in 1 hour and can be used once. " +
		"If you did not request this, ignore this email — your password is unchanged.\n"
	if err := s.sendEmail(user.Email, "Reset your Omeluvo Zone password", body); err != nil {
		s.logger.Printf("send password reset email to %s: %v", user.Email, err)
	}
}

// handleResetPassword consumes a reset token, sets the new password and
// revokes every session (a reset must kick out whoever held the old
// password — or a stolen session).
func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token       string `json:"token"`
		Password    string `json:"password"`
		NewPassword string `json:"new_password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	password := req.Password
	if password == "" {
		password = req.NewPassword
	}
	now := time.Now().UTC()
	hash := auth.HashToken(strings.TrimSpace(req.Token))
	// Peek first so a policy failure does not burn the token; the
	// consume below is still the atomic single-use gate.
	tok, err := s.store.PeekAuthToken(passwordResetKind, hash, now)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_token",
			"Reset link is invalid, expired, or already used. Request a new one.")
		return
	}
	user, ok := s.store.UserByID(tok.UserID)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_token", "Reset link is invalid.")
		return
	}
	if msg := validatePassword(password, user.Email); msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	newHash, err := auth.HashPassword(password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not reset password.")
		return
	}
	if _, err := s.store.ConsumeAuthToken(passwordResetKind, hash, now); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_token",
			"Reset link is invalid, expired, or already used. Request a new one.")
		return
	}
	if err := s.store.UpdateUserPassword(user.ID, newHash); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not reset password.")
		return
	}
	// Revoke ALL sessions, API keys (audit #77: a reset after account
	// compromise must not leave long-lived keys working) and any
	// other outstanding reset links.
	_ = s.store.RevokeAllSessions(user.ID, "")
	if _, err := s.store.RevokeAllAPIKeys(user.ID, now); err != nil {
		s.logger.Printf("revoke api keys on password reset for %s: %v", user.Email, err)
	}
	_ = s.store.InvalidateAuthTokens(user.ID, passwordResetKind, now)
	s.audit(user.ID, "auth.password_reset", user.Email+" ip="+s.clientIP(r))
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(0, 0),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "message": "Password updated. Log in with your new password.",
	})
}

// handleChangePassword is the authenticated flow: current password,
// plus a TOTP/recovery code when 2FA is enabled. Other sessions are
// revoked; the current one stays logged in.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		Password        string `json:"password"` // alias for current_password
		NewPassword     string `json:"new_password"`
		TOTPCode        string `json:"totp_code"`
		RecoveryCode    string `json:"recovery_code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	current := req.CurrentPassword
	if current == "" {
		current = req.Password
	}
	if !auth.VerifyPassword(current, user.PasswordHash) {
		s.audit(user.ID, "auth.password_change_failed", user.Email+" ip="+s.clientIP(r))
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Current password is incorrect.")
		return
	}
	if code := s.checkSecondFactor(user, req.TOTPCode, req.RecoveryCode); code != "" {
		s.audit(user.ID, "auth.password_change_failed", user.Email+" ip="+s.clientIP(r))
		msg := "Enter the 6-digit code from your authenticator app."
		if code == "invalid_totp" {
			msg = "That authenticator or recovery code is not correct."
		}
		writeError(w, http.StatusUnauthorized, code, msg)
		return
	}
	if msg := validatePassword(req.NewPassword, user.Email); msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	if auth.VerifyPassword(req.NewPassword, user.PasswordHash) {
		writeError(w, http.StatusBadRequest, "validation_error",
			"New password must be different from your current password.")
		return
	}
	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not change password.")
		return
	}
	if err := s.store.UpdateUserPassword(user.ID, newHash); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not change password.")
		return
	}
	// Keep this session, revoke every other one, revoke API keys
	// (audit #77) and kill any outstanding reset links.
	_ = s.store.RevokeAllSessions(user.ID, auth.HashToken(sessionToken(r)))
	if _, err := s.store.RevokeAllAPIKeys(user.ID, time.Now().UTC()); err != nil {
		s.logger.Printf("revoke api keys on password change for %s: %v", user.Email, err)
	}
	_ = s.store.InvalidateAuthTokens(user.ID, passwordResetKind, time.Now().UTC())
	s.audit(user.ID, "auth.password_changed", user.Email+" ip="+s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "other_sessions_revoked": true,
	})
}
