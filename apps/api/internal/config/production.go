package config

// Production fail-fast validation (audit #6).
//
// With APP_ENV=production the API must refuse to start on placeholder or
// missing secrets instead of silently degrading (in-memory store,
// "plain:" secret obfuscation, a seeded admin with the example
// password). ValidateProduction is a pure function of Config so every
// refusal is unit-testable; cmd/api calls it before opening the store
// and exits fatally on error. Development behaviour is unchanged.

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/omeluvo-zone/api/internal/auth"
)

// IsProduction reports whether APP_ENV selects production behaviour.
// "prod" is accepted as an alias so a near-miss value cannot silently
// re-enable dev behaviour (mock billing, plain: secrets).
func (c Config) IsProduction() bool {
	switch strings.ToLower(strings.TrimSpace(c.AppEnv)) {
	case "production", "prod":
		return true
	}
	return false
}

// EncryptionMode describes how secrets at rest are protected, for the
// startup log. It never includes the key or any secret value.
func (c Config) EncryptionMode() string {
	if strings.TrimSpace(c.SecretEncryptionKey) != "" {
		return "aes-256-gcm (SECRET_ENCRYPTION_KEY set)"
	}
	if c.IsProduction() {
		return "none (SECRET_ENCRYPTION_KEY unset — production start is refused)"
	}
	return "plain: base64 obfuscation fallback (SECRET_ENCRYPTION_KEY unset; development only)"
}

// isPlaceholder reports whether a value still looks like an example /
// template placeholder rather than a real secret.
func isPlaceholder(v string) bool {
	lower := strings.ToLower(strings.TrimSpace(v))
	for _, marker := range []string{
		"change_me", "changeme", "change-me", "replace_me", "replace-me",
		"your-secret", "your_secret", "placeholder", "example.com",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// secretKeyStrong defines an acceptable SECRET_ENCRYPTION_KEY. The key
// material is SHA-256(passphrase) (see httpapi/secrets.go), so strength
// comes from passphrase entropy: require at least 32 characters (e.g.
// `openssl rand -hex 32` = 64) or a base64 value decoding to 32 random
// bytes, and reject near-constant strings (fewer than 8 distinct bytes)
// however long they are.
func secretKeyStrong(key string) bool {
	key = strings.TrimSpace(key)
	distinct := map[byte]bool{}
	for i := 0; i < len(key); i++ {
		distinct[key[i]] = true
	}
	if len(distinct) < 8 {
		return false
	}
	if len(key) >= 32 {
		return true
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(key); err == nil && len(decoded) >= 32 {
			return true
		}
	}
	return false
}

// criticalEnvValues enumerates the config values that must never carry
// a CHANGE_ME-style placeholder into production. POSTGRES_PASSWORD is
// not an API env var; in the compose deployment it is interpolated into
// DATABASE_URL, so a placeholder there is caught via DATABASE_URL.
func (c Config) criticalEnvValues() []struct{ name, value string } {
	return []struct{ name, value string }{
		{"DATABASE_URL", c.DatabaseURL},
		{"SECRET_ENCRYPTION_KEY", c.SecretEncryptionKey},
		{"ADMIN_EMAIL", c.AdminEmail},
		{"ADMIN_PASSWORD", c.AdminPassword},
		{"ADMIN_NAME", c.AdminName},
		{"WEB_ORIGIN", c.WebOrigin},
		{"PANEL_PUBLIC_URL", c.PanelPublicURL},
		{"API_PUBLIC_URL", c.APIPublicURL},
		{"SMTP_HOST", c.SMTPHost},
		{"SMTP_USER", c.SMTPUser},
		{"SMTP_PASSWORD", c.SMTPPassword},
		{"SMTP_FROM", c.SMTPFrom},
		{"STRIPE_SECRET_KEY", c.StripeSecretKey},
		{"STRIPE_WEBHOOK_SECRET", c.StripeWebhookSecret},
		{"BKASH_APP_KEY", c.BkashAppKey},
		{"BKASH_APP_SECRET", c.BkashAppSecret},
		{"BKASH_USERNAME", c.BkashUsername},
		{"BKASH_PASSWORD", c.BkashPassword},
		{"NAGAD_MERCHANT_ID", c.NagadMerchantID},
		{"NAGAD_PUBLIC_KEY_PEM", c.NagadPublicKeyPEM},
		{"NAGAD_PRIVATE_KEY_PEM", c.NagadPrivateKeyPEM},
		{"AGENT_CA_CERT_PEM", c.AgentCACertPEM},
		{"AGENT_CA_KEY_PEM", c.AgentCAKeyPEM},
		{"AGENT_CA_CERT", c.AgentCACertFile},
		{"AGENT_CA_KEY", c.AgentCAKeyFile},
		{"API_TLS_CERT", c.TLSCertFile},
		{"API_TLS_KEY", c.TLSKeyFile},
		{"API_CLIENT_CA", c.ClientCAFile},
		{"MANUAL_PAYMENT_INSTRUCTIONS", c.ManualPaymentInstructions},
	}
}

// ValidateProduction returns an error listing every production
// misconfiguration, or nil when the config may start (always nil
// outside production). Error messages name variables, never values.
func (c Config) ValidateProduction() error {
	if !c.IsProduction() {
		return nil
	}
	var problems []string

	if strings.TrimSpace(c.DatabaseURL) == "" {
		problems = append(problems,
			"DATABASE_URL is unset (the in-memory store would lose all data on restart)")
	}

	switch key := strings.TrimSpace(c.SecretEncryptionKey); {
	case key == "":
		problems = append(problems,
			"SECRET_ENCRYPTION_KEY is unset (secrets at rest would only be obfuscated)")
	case isPlaceholder(key):
		problems = append(problems,
			"SECRET_ENCRYPTION_KEY is still a placeholder (generate one: openssl rand -hex 32)")
	case !secretKeyStrong(key):
		problems = append(problems,
			"SECRET_ENCRYPTION_KEY is too weak (use at least 32 random characters, e.g. openssl rand -hex 32)")
	}

	// Admin seed: both ADMIN_EMAIL and ADMIN_PASSWORD, or neither (an
	// already-seeded database). Exactly one is a misconfiguration, and
	// a set password must satisfy the account password policy and not
	// be a placeholder/common choice.
	emailSet := strings.TrimSpace(c.AdminEmail) != ""
	passwordSet := c.AdminPassword != ""
	switch {
	case emailSet != passwordSet:
		problems = append(problems,
			"ADMIN_EMAIL and ADMIN_PASSWORD must be set together (or both unset once the admin exists)")
	case emailSet && passwordSet:
		if isPlaceholder(c.AdminEmail) {
			problems = append(problems,
				"ADMIN_EMAIL is still a placeholder (example.com / CHANGE_ME)")
		}
		if isPlaceholder(c.AdminPassword) || isCommonPassword(c.AdminPassword) {
			problems = append(problems,
				"ADMIN_PASSWORD is a placeholder or common password; choose a unique one")
		} else if msg := auth.ValidatePassword(c.AdminPassword, c.AdminEmail); msg != "" {
			problems = append(problems, "ADMIN_PASSWORD fails the password policy: "+msg)
		}
	}

	if c.BillingMockEnabled {
		problems = append(problems,
			"BILLING_MOCK_ENABLED=true is not allowed in production (mock checkout is dev/test only)")
	}

	for _, kv := range c.criticalEnvValues() {
		// The dedicated checks above already report these three.
		if kv.name == "SECRET_ENCRYPTION_KEY" || kv.name == "ADMIN_EMAIL" ||
			kv.name == "ADMIN_PASSWORD" {
			continue
		}
		if kv.value != "" && isPlaceholder(kv.value) {
			problems = append(problems,
				kv.name+" still contains a placeholder value (CHANGE_ME/example)")
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("refusing to start with APP_ENV=production: %s",
			strings.Join(problems, "; "))
	}
	return nil
}

// isCommonPassword catches the handful of guessable admin passwords
// that would otherwise pass the length/letter/digit policy.
func isCommonPassword(pw string) bool {
	lower := strings.ToLower(pw)
	for _, marker := range []string{
		"password", "admin123", "letmein", "qwerty", "omeluvo",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
