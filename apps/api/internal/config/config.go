// Package config loads API configuration from environment variables.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime configuration for the API server.
type Config struct {
	Port           string
	WebOrigin      string
	AdminEmail     string
	AdminPassword  string
	SessionTTL     time.Duration
	JoinTokenTTL   time.Duration
	PanelPublicURL string
	APIPublicURL   string // API_PUBLIC_URL: webhook/callback base (defaults to panel URL)
	DatabaseURL    string // empty = in-memory store (dev/tests)
	TLSCertFile    string // optional: serve HTTPS/WSS directly
	TLSKeyFile     string
	ClientCAFile   string // optional mTLS: verify agent client certs if presented
	// Phase 3
	SecretEncryptionKey string // SECRET_ENCRYPTION_KEY: encrypts S3/Telegram secrets at rest
	SMTPHost            string
	SMTPPort            string
	SMTPUser            string
	SMTPPassword        string
	SMTPFrom            string
	TelegramAPIBase     string // default https://api.telegram.org (override for tests)
	// Phase 4 billing. No real merchant credentials exist yet: every
	// gateway is config-gated and reports "not configured" until env is set.
	AppEnv                    string // APP_ENV; "production" disables the mock gateway
	BillingMockEnabled        bool   // BILLING_MOCK_ENABLED (dev/tests only)
	StripeSecretKey           string
	StripeWebhookSecret       string
	StripeAPIBase             string
	BkashBaseURL              string
	BkashAppKey               string
	BkashAppSecret            string
	BkashUsername             string
	BkashPassword             string
	NagadBaseURL              string
	NagadMerchantID           string
	NagadPublicKeyPEM         string
	NagadPrivateKeyPEM        string
	ManualPaymentInstructions string
	// Phase 5 hardening.
	AgentCACertPEM         string // AGENT_CA_CERT_PEM: panel CA for agent mTLS issuance
	AgentCAKeyPEM          string // AGENT_CA_KEY_PEM (ECDSA)
	AgentCACertFile        string // AGENT_CA_CERT file alternative
	AgentCAKeyFile         string // AGENT_CA_KEY file alternative
	RateLimitAuthPerMinute int    // RATE_LIMIT_AUTH_PER_MINUTE (default 30)
	RateLimitAPIPerMinute  int    // RATE_LIMIT_API_PER_MINUTE (default 600)
}

// Load reads configuration from the environment, applying defaults:
//
//	PORT                   (default "8080")
//	WEB_ORIGIN             (default "http://localhost:3000")
//	ADMIN_EMAIL            (seed admin when set together with ADMIN_PASSWORD)
//	ADMIN_PASSWORD
//	SESSION_TTL_HOURS      (default 168)
//	JOIN_TOKEN_TTL_MINUTES (default 30)
//	PANEL_PUBLIC_URL       (default "http://localhost:8080")
//	DATABASE_URL           (Postgres DSN; empty = in-memory store)
func Load() Config {
	return Config{
		Port:                      envOr("PORT", "8080"),
		WebOrigin:                 strings.TrimRight(envOr("WEB_ORIGIN", "http://localhost:3000"), "/"),
		AdminEmail:                strings.ToLower(strings.TrimSpace(os.Getenv("ADMIN_EMAIL"))),
		AdminPassword:             os.Getenv("ADMIN_PASSWORD"),
		SessionTTL:                time.Duration(envIntOr("SESSION_TTL_HOURS", 168)) * time.Hour,
		JoinTokenTTL:              time.Duration(envIntOr("JOIN_TOKEN_TTL_MINUTES", 30)) * time.Minute,
		PanelPublicURL:            strings.TrimRight(envOr("PANEL_PUBLIC_URL", "http://localhost:8080"), "/"),
		APIPublicURL:              strings.TrimRight(envOr("API_PUBLIC_URL", envOr("PANEL_PUBLIC_URL", "http://localhost:8080")), "/"),
		DatabaseURL:               strings.TrimSpace(os.Getenv("DATABASE_URL")),
		TLSCertFile:               strings.TrimSpace(os.Getenv("API_TLS_CERT")),
		TLSKeyFile:                strings.TrimSpace(os.Getenv("API_TLS_KEY")),
		ClientCAFile:              strings.TrimSpace(os.Getenv("API_CLIENT_CA")),
		SecretEncryptionKey:       os.Getenv("SECRET_ENCRYPTION_KEY"),
		SMTPHost:                  strings.TrimSpace(os.Getenv("SMTP_HOST")),
		SMTPPort:                  envOr("SMTP_PORT", "587"),
		SMTPUser:                  strings.TrimSpace(os.Getenv("SMTP_USER")),
		SMTPPassword:              os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:                  strings.TrimSpace(os.Getenv("SMTP_FROM")),
		TelegramAPIBase:           strings.TrimRight(envOr("TELEGRAM_API_BASE", "https://api.telegram.org"), "/"),
		AppEnv:                    strings.ToLower(envOr("APP_ENV", "development")),
		BillingMockEnabled:        envBool("BILLING_MOCK_ENABLED"),
		StripeSecretKey:           strings.TrimSpace(os.Getenv("STRIPE_SECRET_KEY")),
		StripeWebhookSecret:       strings.TrimSpace(os.Getenv("STRIPE_WEBHOOK_SECRET")),
		StripeAPIBase:             strings.TrimRight(envOr("STRIPE_API_BASE", "https://api.stripe.com"), "/"),
		BkashBaseURL:              strings.TrimRight(envOr("BKASH_BASE_URL", "https://tokenized.sandbox.bka.sh/v1.2.0-beta"), "/"),
		BkashAppKey:               strings.TrimSpace(os.Getenv("BKASH_APP_KEY")),
		BkashAppSecret:            strings.TrimSpace(os.Getenv("BKASH_APP_SECRET")),
		BkashUsername:             strings.TrimSpace(os.Getenv("BKASH_USERNAME")),
		BkashPassword:             strings.TrimSpace(os.Getenv("BKASH_PASSWORD")),
		NagadBaseURL:              strings.TrimRight(envOr("NAGAD_BASE_URL", "https://sandbox-ssl.mynagad.com:10080/remote-payment-gateway-1.0/api/dfs"), "/"),
		NagadMerchantID:           strings.TrimSpace(os.Getenv("NAGAD_MERCHANT_ID")),
		NagadPublicKeyPEM:         pemEnv("NAGAD_PUBLIC_KEY_PEM"),
		NagadPrivateKeyPEM:        pemEnv("NAGAD_PRIVATE_KEY_PEM"),
		ManualPaymentInstructions: strings.TrimSpace(os.Getenv("MANUAL_PAYMENT_INSTRUCTIONS")),
		AgentCACertPEM:            pemEnv("AGENT_CA_CERT_PEM"),
		AgentCAKeyPEM:             pemEnv("AGENT_CA_KEY_PEM"),
		AgentCACertFile:           strings.TrimSpace(os.Getenv("AGENT_CA_CERT")),
		AgentCAKeyFile:            strings.TrimSpace(os.Getenv("AGENT_CA_KEY")),
		RateLimitAuthPerMinute:    envIntOr("RATE_LIMIT_AUTH_PER_MINUTE", 30),
		RateLimitAPIPerMinute:     envIntOr("RATE_LIMIT_API_PER_MINUTE", 600),
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes"
}

// pemEnv accepts a PEM block with literal \n escapes (common in .env files).
func pemEnv(key string) string {
	return strings.ReplaceAll(strings.TrimSpace(os.Getenv(key)), `\n`, "\n")
}
