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
		Port:                envOr("PORT", "8080"),
		WebOrigin:           strings.TrimRight(envOr("WEB_ORIGIN", "http://localhost:3000"), "/"),
		AdminEmail:          strings.ToLower(strings.TrimSpace(os.Getenv("ADMIN_EMAIL"))),
		AdminPassword:       os.Getenv("ADMIN_PASSWORD"),
		SessionTTL:          time.Duration(envIntOr("SESSION_TTL_HOURS", 168)) * time.Hour,
		JoinTokenTTL:        time.Duration(envIntOr("JOIN_TOKEN_TTL_MINUTES", 30)) * time.Minute,
		PanelPublicURL:      strings.TrimRight(envOr("PANEL_PUBLIC_URL", "http://localhost:8080"), "/"),
		DatabaseURL:         strings.TrimSpace(os.Getenv("DATABASE_URL")),
		TLSCertFile:         strings.TrimSpace(os.Getenv("API_TLS_CERT")),
		TLSKeyFile:          strings.TrimSpace(os.Getenv("API_TLS_KEY")),
		ClientCAFile:        strings.TrimSpace(os.Getenv("API_CLIENT_CA")),
		SecretEncryptionKey: os.Getenv("SECRET_ENCRYPTION_KEY"),
		SMTPHost:            strings.TrimSpace(os.Getenv("SMTP_HOST")),
		SMTPPort:            envOr("SMTP_PORT", "587"),
		SMTPUser:            strings.TrimSpace(os.Getenv("SMTP_USER")),
		SMTPPassword:        os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:            strings.TrimSpace(os.Getenv("SMTP_FROM")),
		TelegramAPIBase:     strings.TrimRight(envOr("TELEGRAM_API_BASE", "https://api.telegram.org"), "/"),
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
