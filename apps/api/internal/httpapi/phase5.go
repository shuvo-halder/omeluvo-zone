package httpapi

// Phase 5 account security: app-secret encryption at rest, TOTP 2FA with
// recovery codes, email verification, password policy, session management.

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// --- app secrets at rest ----------------------------------------------------

// encryptSecretsMap encrypts every value for storage. With
// SECRET_ENCRYPTION_KEY set this is AES-256-GCM ("enc:v1:"); without it
// the "plain:" obfuscation fallback applies in development only — in
// production it errors (audit #6, see secrets.go).
func (s *Server) encryptSecretsMap(in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for k, v := range in {
		enc, err := s.encryptSecret(v)
		if err != nil {
			return nil, err
		}
		out[k] = enc
	}
	return out, nil
}

// decryptSecretsMap reverses encryptSecretsMap. Legacy plaintext rows
// (pre-Phase 5) pass through in development; in production
// decryptSecret refuses them (audit #80) and they are blanked here so
// the plaintext never reaches an app spec or API response.
func (s *Server) decryptSecretsMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		plain, err := s.decryptSecret(v)
		if err != nil {
			s.logger.Printf("decrypt app secret %s: %v", k, err)
			if isEncryptedSecret(v) {
				// Wrong/missing key: leave the ciphertext in place
				// rather than silently blanking the secret; the app
				// will fail loudly and the operator can fix the key.
				plain = v
			} else {
				plain = ""
			}
		}
		out[k] = plain
	}
	return out
}

// App env vars are encrypted at rest exactly like generated secrets
// (audit #69): stored Server.Env values are "enc:v1:..." (or the dev
// "plain:" fallback). Legacy plaintext rows pass through decrypt and
// are re-encrypted by MigratePlaintextSecrets at startup.
func (s *Server) encryptEnvMap(in map[string]string) (map[string]string, error) {
	return s.encryptSecretsMap(in)
}

func (s *Server) decryptEnvMap(in map[string]string) map[string]string {
	return s.decryptSecretsMap(in)
}

func isEncryptedSecret(v string) bool {
	return strings.HasPrefix(v, "enc:v1:") || strings.HasPrefix(v, "plain:")
}

// migrateSecretsMap re-encrypts a secrets/env map value by value
// (audit #80): enc:v1: values are left byte-identical (the old sweep
// re-encrypted the whole map, double-encrypting already-encrypted
// values whenever one plaintext sibling existed), plain: values are
// decoded and properly encrypted when a key is configured, and
// unprefixed legacy plaintext is encrypted. Returns the new map and
// whether anything changed.
func (s *Server) migrateSecretsMap(in map[string]string) (map[string]string, bool, error) {
	out := make(map[string]string, len(in))
	changed := false
	for k, v := range in {
		switch {
		case v == "" || strings.HasPrefix(v, "enc:v1:"):
			out[k] = v
		case strings.HasPrefix(v, "plain:"):
			if s.cfg.SecretEncryptionKey == "" {
				// Dev without a key: plain: is the storage format;
				// production without a key cannot encrypt either
				// (startup validation refuses that config anyway).
				out[k] = v
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(v, "plain:"))
			if err != nil {
				return nil, false, fmt.Errorf("decode plain: secret %s: %w", k, err)
			}
			enc, err := s.encryptSecret(string(raw))
			if err != nil {
				return nil, false, err
			}
			out[k] = enc
			changed = true
		default: // legacy unprefixed plaintext
			enc, err := s.encryptSecret(v)
			if err != nil {
				return nil, false, err
			}
			out[k] = enc
			changed = true
		}
	}
	return out, changed, nil
}

// MigratePlaintextSecrets re-encrypts any pre-Phase 5 plaintext app
// secrets and any plaintext app env vars (audit #69) in place, plus
// plain: values when an encryption key is configured (audit #80).
// Called once at API startup; returns rows updated.
func (s *Server) MigratePlaintextSecrets() int {
	updated := 0
	for _, srv := range s.store.ListAllServers() {
		changed := false
		if enc, didChange, err := s.migrateSecretsMap(srv.Secrets); err != nil {
			s.logger.Printf("migrate plaintext secrets for server %s: %v", srv.ID, err)
		} else if didChange {
			if err := s.store.UpdateServerSecrets(srv.ID, enc); err == nil {
				changed = true
			}
		}
		if enc, didChange, err := s.migrateSecretsMap(srv.Env); err != nil {
			s.logger.Printf("migrate plaintext env for server %s: %v", srv.ID, err)
		} else if didChange {
			if err := s.store.UpdateServerEnv(srv.ID, enc); err == nil {
				changed = true
			}
		}
		if changed {
			updated++
		}
	}
	return updated
}

// --- password policy ----------------------------------------------------------

// validatePassword enforces the account password policy (auth.ValidatePassword).
func validatePassword(password, email string) string {
	return auth.ValidatePassword(password, email)
}

// --- email verification -------------------------------------------------------

const emailVerifyTTL = 24 * time.Hour

// sendVerificationEmail creates a token and delivers the link via SMTP
// when configured; otherwise logs it (dev) so the flow stays testable.
func (s *Server) sendVerificationEmail(user store.User) {
	token, err := auth.GenerateToken()
	if err != nil {
		return
	}
	now := time.Now().UTC()
	if err := s.store.CreateAuthToken(store.AuthToken{
		ID: auth.NewID(), UserID: user.ID, Kind: "email_verify",
		TokenHash: auth.HashToken(token), ExpiresAt: now.Add(emailVerifyTTL),
		CreatedAt: now,
	}); err != nil {
		s.logger.Printf("email verify token: %v", err)
		return
	}
	link := s.cfg.PanelPublicURL + "/verify-email?token=" + url.QueryEscape(token)
	if !s.smtpConfigured() {
		if s.cfg.IsProduction() {
			// #55: a verification link in production logs is an
			// account-takeover token for anyone with log access.
			s.logger.Printf("email verification for %s cannot be sent: SMTP is unset (configure SMTP in Admin → Settings)", user.Email)
			return
		}
		s.logger.Printf("email verification for %s (SMTP unset, dev link): %s", user.Email, link)
		return
	}
	body := "Welcome to Omeluvo Zone.\n\nConfirm your email address:\n" + link +
		"\n\nThe link expires in 24 hours. If you did not create this account, ignore this email.\n"
	if err := s.sendEmail(user.Email, "Verify your Omeluvo Zone email", body); err != nil {
		s.logger.Printf("send verification email to %s: %v", user.Email, err)
	}
}

func (s *Server) handleVerifyEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	tok, err := s.store.ConsumeAuthToken("email_verify", auth.HashToken(strings.TrimSpace(req.Token)), time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_token", "Verification link is invalid, expired, or already used.")
		return
	}
	user, ok := s.store.UserByID(tok.UserID)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_token", "Verification link is invalid.")
		return
	}
	now := time.Now().UTC()
	user.EmailVerifiedAt = &now
	if err := s.store.UpdateUserSecurity(user); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not verify email.")
		return
	}
	s.audit(user.ID, "auth.email_verified", user.Email)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "email_verified": true})
}

func (s *Server) handleResendVerification(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if user.EmailVerifiedAt != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "email_verified": true})
		return
	}
	s.sendVerificationEmail(user)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "email_verified": false})
}

// --- TOTP 2FA -----------------------------------------------------------------

func (s *Server) handleTwoFactorStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":             user.TOTPEnabled,
		"pending":             user.TOTPSecret != "" && !user.TOTPEnabled,
		"recovery_codes_left": len(user.RecoveryCodeHashes),
		"email_verified":      user.EmailVerifiedAt != nil,
	})
}

// handleTwoFactorEnroll starts enrollment: a fresh secret is stored
// encrypted but not enabled until the user proves possession with a code.
func (s *Server) handleTwoFactorEnroll(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	// Audit #77: enrolling 2FA is step-up gated — a stolen session
	// must not be able to attach the attacker's authenticator.
	var req stepUpFields
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.requireStepUp(w, r, user, req, "two_factor_enroll") {
		return
	}
	if user.TOTPEnabled {
		writeError(w, http.StatusConflict, "two_factor_enabled", "Two-factor authentication is already enabled. Disable it first to re-enroll.")
		return
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not start 2FA enrollment.")
		return
	}
	encSecret, err := s.encryptSecret(secret)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not start 2FA enrollment.")
		return
	}
	user.TOTPSecret = encSecret
	user.TOTPEnabled = false
	if err := s.store.UpdateUserSecurity(user); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not start 2FA enrollment.")
		return
	}
	otpauth := fmt.Sprintf("otpauth://totp/%s:%s?secret=%s&issuer=%s&period=30&digits=6",
		url.PathEscape("Omeluvo Zone"), url.PathEscape(user.Email), secret, url.QueryEscape("Omeluvo Zone"))
	writeJSON(w, http.StatusOK, map[string]any{
		"secret":      secret,
		"otpauth_url": otpauth,
		"note":        "Add this to your authenticator app, then confirm with a code to enable 2FA.",
	})
}

func (s *Server) handleTwoFactorVerify(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if user.TOTPSecret == "" || user.TOTPEnabled {
		writeError(w, http.StatusBadRequest, "two_factor_not_pending", "No pending 2FA enrollment. Start enrollment first.")
		return
	}
	secret, err := s.decryptSecret(user.TOTPSecret)
	// No step claim here (see verifyAndClaimTOTP): enrollment is an
	// authenticated possession proof; the code stays single-use for login.
	if err != nil || !auth.VerifyTOTP(secret, req.Code, time.Now().UTC()) {
		s.audit(user.ID, "auth.two_factor_verify_failed", user.Email)
		writeError(w, http.StatusUnauthorized, "invalid_totp", "That code is not correct. Check your authenticator app and try again.")
		return
	}
	codes, err := auth.GenerateRecoveryCodes(8)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not enable 2FA.")
		return
	}
	user.TOTPEnabled = true
	user.RecoveryCodeHashes = make([]string, len(codes))
	for i, c := range codes {
		user.RecoveryCodeHashes[i] = auth.HashToken(auth.NormalizeRecoveryCode(c))
	}
	if err := s.store.UpdateUserSecurity(user); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not enable 2FA.")
		return
	}
	s.audit(user.ID, "auth.two_factor_enabled", user.Email)
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":        true,
		"recovery_codes": codes,
		"note":           "Save these recovery codes now — each works once if you lose your authenticator.",
	})
}

func (s *Server) handleTwoFactorDisable(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req stepUpFields
	if !decodeJSON(w, r, &req) {
		return
	}
	// Audit #77: password + TOTP (when enabled), unified as
	// 403 step_up_required. Recovery codes are accepted too, so a
	// user who lost their authenticator is not locked out of
	// disabling 2FA.
	if !s.requireStepUp(w, r, user, req, "two_factor_disable") {
		s.audit(user.ID, "auth.two_factor_disable_failed", user.Email)
		return
	}
	user.TOTPSecret = ""
	user.TOTPEnabled = false
	user.RecoveryCodeHashes = nil
	if err := s.store.UpdateUserSecurity(user); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not disable 2FA.")
		return
	}
	s.audit(user.ID, "auth.two_factor_disabled", user.Email)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
}

// verifyAndClaimTOTP verifies a TOTP code and atomically claims its
// time-step so the same code cannot be replayed within its validity
// window (audit #69). Used for login, password change and 2FA
// disable. Enrollment confirmation deliberately does not claim: it is
// an authenticated possession proof, and the code remains usable
// exactly once for the first login.
func (s *Server) verifyAndClaimTOTP(user store.User, code string) bool {
	secret, err := s.decryptSecret(user.TOTPSecret)
	if err != nil {
		s.logger.Printf("decrypt totp secret for %s: %v", user.ID, err)
		return false
	}
	step, ok := auth.VerifyTOTPStep(secret, code, time.Now().UTC())
	if !ok {
		return false
	}
	claimed, err := s.store.ClaimTOTPStep(user.ID, step)
	if err != nil {
		s.logger.Printf("claim totp step for %s: %v", user.ID, err)
		return false
	}
	if !claimed {
		s.audit(user.ID, "auth.totp_replay_rejected", user.Email)
	}
	return claimed
}

// checkSecondFactor validates a login's TOTP or recovery code. Recovery
// codes are consumed. Returns an error code ("" = ok).
func (s *Server) checkSecondFactor(user store.User, totpCode, recoveryCode string) string {
	if !user.TOTPEnabled {
		return ""
	}
	if strings.TrimSpace(totpCode) != "" {
		if s.verifyAndClaimTOTP(user, totpCode) {
			return ""
		}
		return "invalid_totp"
	}
	if strings.TrimSpace(recoveryCode) != "" {
		hash := auth.HashToken(auth.NormalizeRecoveryCode(recoveryCode))
		for i, h := range user.RecoveryCodeHashes {
			if h == hash {
				user.RecoveryCodeHashes = append(user.RecoveryCodeHashes[:i], user.RecoveryCodeHashes[i+1:]...)
				_ = s.store.UpdateUserSecurity(user)
				s.audit(user.ID, "auth.recovery_code_used", user.Email)
				return ""
			}
		}
		return "invalid_totp"
	}
	return "totp_required"
}

// --- sessions -----------------------------------------------------------------

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	currentHash := auth.HashToken(sessionToken(r))
	now := time.Now().UTC()
	out := []map[string]any{}
	for _, sess := range s.store.ListSessionsByUser(user.ID) {
		out = append(out, map[string]any{
			"id":         sess.ID,
			"ip":         sess.IP,
			"user_agent": sess.UserAgent,
			"created_at": sess.CreatedAt.UTC().Format(time.RFC3339),
			"expires_at": sess.ExpiresAt.UTC().Format(time.RFC3339),
			"revoked":    sess.Revoked,
			"expired":    !now.Before(sess.ExpiresAt),
			"current":    sess.TokenHash == currentHash,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func (s *Server) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if err := s.store.RevokeSessionByID(user.ID, r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Session not found.")
		return
	}
	s.audit(user.ID, "auth.session_revoked", r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
