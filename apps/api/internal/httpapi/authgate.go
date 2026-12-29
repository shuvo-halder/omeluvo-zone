package httpapi

// Step-up auth + verified-email gates for sensitive actions
// (audit #77). A stolen session cookie alone must not be enough to
// enroll/disable 2FA, mint API keys, or grant team admin: the caller
// re-proves the current password (plus a TOTP/recovery code when 2FA
// is enabled). Missing/wrong proof is 403 step_up_required so the UI
// can prompt and retry the same request with the fields filled in.

import (
	"net/http"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// stepUpFields are the re-authentication fields accepted in request
// bodies. password/current_password and totp_code/code are aliases
// (existing endpoints used both spellings).
type stepUpFields struct {
	Password        string `json:"password"`
	CurrentPassword string `json:"current_password"`
	TOTPCode        string `json:"totp_code"`
	Code            string `json:"code"`
	RecoveryCode    string `json:"recovery_code"`
}

func (f stepUpFields) password() string {
	if f.CurrentPassword != "" {
		return f.CurrentPassword
	}
	return f.Password
}

func (f stepUpFields) totpCode() string {
	if f.TOTPCode != "" {
		return f.TOTPCode
	}
	return f.Code
}

// requireStepUp verifies password (+ second factor when enabled).
// action names the gated operation for the audit trail.
func (s *Server) requireStepUp(w http.ResponseWriter, r *http.Request, user store.User, f stepUpFields, action string) bool {
	if f.password() == "" || !auth.VerifyPassword(f.password(), user.PasswordHash) {
		s.audit(user.ID, "auth.step_up_failed", action+" bad_password ip="+s.clientIP(r))
		writeError(w, http.StatusForbidden, "step_up_required",
			"Confirm your current password to continue.")
		return false
	}
	if code := s.checkSecondFactor(user, f.totpCode(), f.RecoveryCode); code != "" {
		s.audit(user.ID, "auth.step_up_failed", action+" "+code+" ip="+s.clientIP(r))
		writeError(w, http.StatusForbidden, "step_up_required",
			"Enter the 6-digit code from your authenticator app to continue.")
		return false
	}
	return true
}

// requireVerifiedEmail gates sensitive creation actions on a verified
// email (audit #77): API-key create, join-token create, team invite
// create, enabling host tools. The gate is active whenever
// verification is actually deliverable or enforced — SMTP configured
// (DB or env) or APP_ENV=production. In a development instance with
// no SMTP the verification link cannot be delivered at all, so gating
// there would brick local onboarding with no way to comply; in
// production without SMTP an admin can verify the user manually
// (POST /api/v1/admin/users/{id}/verify-email).
func (s *Server) requireVerifiedEmail(w http.ResponseWriter, user store.User) bool {
	if user.EmailVerifiedAt != nil {
		return true
	}
	if !s.cfg.IsProduction() && !s.smtpConfigured() {
		return true
	}
	writeError(w, http.StatusForbidden, "email_not_verified",
		"Verify your email address first (check your inbox for the verification link), then try again.")
	return false
}
