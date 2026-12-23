package config

// Audit #6: production fail-fast validation.

import (
	"encoding/base64"
	"strings"
	"testing"
)

// validProduction is a config that must be allowed to start.
func validProduction() Config {
	return Config{
		AppEnv:              "production",
		DatabaseURL:         "postgres://omeluvo:s3cret-db-pass@postgres:5432/omeluvo_zone?sslmode=disable",
		SecretEncryptionKey: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		AdminEmail:          "owner@omeluvo.online",
		AdminPassword:       "Tr7!wqz9Lm2x",
		AdminName:           "Owner",
		WebOrigin:           "https://zone.omeluvo.online",
		PanelPublicURL:      "https://zone.omeluvo.online",
		APIPublicURL:        "https://zone.omeluvo.online",
	}
}

func TestValidateProductionAcceptsValidAndDev(t *testing.T) {
	if err := validProduction().ValidateProduction(); err != nil {
		t.Fatalf("valid production config refused: %v", err)
	}
	// Both admin vars unset (already-seeded DB) is allowed.
	cfg := validProduction()
	cfg.AdminEmail, cfg.AdminPassword = "", ""
	if err := cfg.ValidateProduction(); err != nil {
		t.Fatalf("production without admin seed vars refused: %v", err)
	}
	// Development is unchanged: everything missing/placeholder is fine.
	for _, env := range []string{"", "development", "test", "staging"} {
		cfg := Config{AppEnv: env}
		if err := cfg.ValidateProduction(); err != nil {
			t.Fatalf("APP_ENV=%q refused: %v", env, err)
		}
	}
	// A base64 key decoding to 32 bytes is strong enough.
	cfg = validProduction()
	cfg.SecretEncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	// (all-zero bytes: distinct-byte check must still reject it)
	if err := cfg.ValidateProduction(); err == nil {
		t.Fatal("all-zero base64 key accepted")
	}
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i*7 + 1)
	}
	cfg.SecretEncryptionKey = base64.StdEncoding.EncodeToString(raw)
	if err := cfg.ValidateProduction(); err != nil {
		t.Fatalf("base64 32-byte key refused: %v", err)
	}
}

func TestValidateProductionRefusals(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string // substring naming the variable
	}{
		{"database unset", func(c *Config) { c.DatabaseURL = "" }, "DATABASE_URL"},
		{"database placeholder", func(c *Config) {
			c.DatabaseURL = "postgres://omeluvo:CHANGE_ME@postgres:5432/db"
		}, "DATABASE_URL"},
		{"secret key unset", func(c *Config) { c.SecretEncryptionKey = "" }, "SECRET_ENCRYPTION_KEY"},
		{"secret key placeholder", func(c *Config) {
			c.SecretEncryptionKey = "CHANGE_ME_openssl_rand_hex_32"
		}, "SECRET_ENCRYPTION_KEY"},
		{"secret key short", func(c *Config) { c.SecretEncryptionKey = "test-key" }, "SECRET_ENCRYPTION_KEY"},
		{"secret key repeated", func(c *Config) {
			c.SecretEncryptionKey = strings.Repeat("a", 64)
		}, "SECRET_ENCRYPTION_KEY"},
		{"admin password only", func(c *Config) { c.AdminEmail = "" }, "ADMIN_EMAIL"},
		{"admin email only", func(c *Config) { c.AdminPassword = "" }, "ADMIN_PASSWORD"},
		{"admin email placeholder", func(c *Config) { c.AdminEmail = "you@example.com" }, "ADMIN_EMAIL"},
		{"admin password placeholder", func(c *Config) {
			c.AdminPassword = "CHANGE_ME_strong_password_1"
		}, "ADMIN_PASSWORD"},
		{"admin password weak policy", func(c *Config) { c.AdminPassword = "short1" }, "ADMIN_PASSWORD"},
		{"admin password no digit", func(c *Config) { c.AdminPassword = "onlyletterslong" }, "ADMIN_PASSWORD"},
		{"admin password common", func(c *Config) { c.AdminPassword = "Password12345" }, "ADMIN_PASSWORD"},
		{"mock billing", func(c *Config) { c.BillingMockEnabled = true }, "BILLING_MOCK_ENABLED"},
		{"stripe placeholder", func(c *Config) { c.StripeSecretKey = "CHANGE_ME" }, "STRIPE_SECRET_KEY"},
		{"smtp placeholder", func(c *Config) { c.SMTPPassword = "CHANGE_ME" }, "SMTP_PASSWORD"},
		{"bkash placeholder", func(c *Config) { c.BkashAppSecret = "CHANGE_ME" }, "BKASH_APP_SECRET"},
		{"nagad placeholder", func(c *Config) { c.NagadPrivateKeyPEM = "CHANGE_ME" }, "NAGAD_PRIVATE_KEY_PEM"},
		{"agent ca placeholder", func(c *Config) { c.AgentCAKeyPEM = "CHANGE_ME" }, "AGENT_CA_KEY_PEM"},
		{"web origin placeholder", func(c *Config) { c.WebOrigin = "https://CHANGE_ME.example.org" }, "WEB_ORIGIN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validProduction()
			tc.mutate(&cfg)
			err := cfg.ValidateProduction()
			if err == nil {
				t.Fatalf("config accepted, want refusal mentioning %s", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %s", err, tc.want)
			}
		})
	}
	// A distinctive secret value never appears in the error.
	cfg := validProduction()
	cfg.StripeSecretKey = "CHANGE_ME_distinctive_value_12345"
	if err := cfg.ValidateProduction(); err == nil ||
		strings.Contains(err.Error(), "distinctive_value") {
		t.Fatalf("error leaks secret value or missing: %v", err)
	}
	// "prod" alias is production too.
	cfg = Config{AppEnv: "prod"}
	if err := cfg.ValidateProduction(); err == nil {
		t.Fatal("APP_ENV=prod with no secrets accepted")
	}
	if !cfg.IsProduction() || (Config{AppEnv: "development"}).IsProduction() {
		t.Fatal("IsProduction mismatch")
	}
}

func TestEncryptionModeLogLine(t *testing.T) {
	if got := validProduction().EncryptionMode(); !strings.Contains(got, "aes-256-gcm") {
		t.Fatalf("mode with key: %q", got)
	}
	if got := (Config{AppEnv: "development"}).EncryptionMode(); !strings.Contains(got, "plain:") {
		t.Fatalf("dev mode without key: %q", got)
	}
	if got := (Config{AppEnv: "production"}).EncryptionMode(); !strings.Contains(got, "refused") {
		t.Fatalf("prod mode without key: %q", got)
	}
	// The key value itself is never in the log line.
	cfg := validProduction()
	if strings.Contains(cfg.EncryptionMode(), cfg.SecretEncryptionKey) {
		t.Fatal("encryption mode leaks the key")
	}
}
