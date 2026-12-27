// Package config loads API configuration from environment variables.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime configuration for the API server.
type Config struct {
	Port           string
	WebOrigin      string // WEB_ORIGIN: comma-separated allowed browser origins (CORS + browser WebSockets)
	AdminEmail     string
	AdminPassword  string
	AdminName      string // ADMIN_NAME: display name for the seeded admin (optional)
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
	// Merchant-of-record fallback (Stripe may be unavailable from
	// Bangladesh): Lemon Squeezy + Paddle Billing v2. Config-gated
	// like every gateway; variant/price ids are per plan slug.
	LemonSqueezyAPIKey        string
	LemonSqueezyStoreID       string
	LemonSqueezyVariantPro    string
	LemonSqueezyVariantTeam   string
	LemonSqueezyWebhookSecret string
	LemonSqueezyAPIBase       string
	PaddleAPIKey              string
	PaddlePricePro            string
	PaddlePriceTeam           string
	PaddleWebhookSecret       string
	PaddleEnv                 string // sandbox | production
	PaddleAPIBase             string // derived from PaddleEnv unless overridden
	// VATRatePercent is VAT_RATE: VAT percent added on top of plan
	// prices at invoice creation (audit #9). Default 0 = no VAT.
	// Existing invoices are never repriced.
	VATRatePercent float64
	// Phase 5 hardening.
	AgentCACertPEM  string // AGENT_CA_CERT_PEM: panel CA for agent mTLS issuance
	AgentCAKeyPEM   string // AGENT_CA_KEY_PEM (ECDSA)
	AgentCACertFile string // AGENT_CA_CERT file alternative
	AgentCAKeyFile  string // AGENT_CA_KEY file alternative
	// Agent auto-update: latest known agent release (e.g. "v0.7.0");
	// empty = unknown, no update nag. Release assets + sha256sums.txt
	// are fetched from AgentReleaseBaseURL/<version>/…
	AgentLatestVersion     string // AGENT_LATEST_VERSION
	AgentReleaseBaseURL    string // AGENT_RELEASE_BASE_URL
	RateLimitAuthPerMinute int    // RATE_LIMIT_AUTH_PER_MINUTE (default 30)
	RateLimitAPIPerMinute  int    // RATE_LIMIT_API_PER_MINUTE (default 600)
	// TrustedProxies is TRUSTED_PROXIES: comma-separated IPs/CIDRs of
	// reverse proxies whose X-Forwarded-For header may be honoured.
	// Empty (default) trusts nobody: XFF is ignored entirely.
	TrustedProxies string
}

// Load reads configuration from the environment, applying defaults:
//
//	PORT                   (default "8080")
//	WEB_ORIGIN             (comma-separated origins; default "http://localhost:3000";
//	                        CORS_ALLOWED_ORIGINS accepted as a legacy alias)
//	ADMIN_EMAIL            (seed admin when set together with ADMIN_PASSWORD)
//	ADMIN_PASSWORD
//	SESSION_TTL_HOURS      (default 168)
//	JOIN_TOKEN_TTL_MINUTES (default 120; Docker install on a slow VPS
//	                        can take a while before the agent registers)
//	PANEL_PUBLIC_URL       (default "http://localhost:8080")
//	DATABASE_URL           (Postgres DSN; empty = in-memory store)
func Load() Config {
	return Config{
		Port:                      envOr("PORT", "8080"),
		WebOrigin:                 envOr("WEB_ORIGIN", envOr("CORS_ALLOWED_ORIGINS", "http://localhost:3000")),
		AdminEmail:                strings.ToLower(strings.TrimSpace(os.Getenv("ADMIN_EMAIL"))),
		AdminPassword:             os.Getenv("ADMIN_PASSWORD"),
		AdminName:                 strings.TrimSpace(os.Getenv("ADMIN_NAME")),
		SessionTTL:                time.Duration(envIntOr("SESSION_TTL_HOURS", 168)) * time.Hour,
		JoinTokenTTL:              time.Duration(envIntOr("JOIN_TOKEN_TTL_MINUTES", 120)) * time.Minute,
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
		LemonSqueezyAPIKey:        strings.TrimSpace(os.Getenv("LEMONSQUEEZY_API_KEY")),
		LemonSqueezyStoreID:       strings.TrimSpace(os.Getenv("LEMONSQUEEZY_STORE_ID")),
		LemonSqueezyVariantPro:    strings.TrimSpace(os.Getenv("LEMONSQUEEZY_VARIANT_PRO")),
		LemonSqueezyVariantTeam:   strings.TrimSpace(os.Getenv("LEMONSQUEEZY_VARIANT_TEAM")),
		LemonSqueezyWebhookSecret: strings.TrimSpace(os.Getenv("LEMONSQUEEZY_WEBHOOK_SECRET")),
		LemonSqueezyAPIBase:       strings.TrimRight(envOr("LEMONSQUEEZY_API_BASE", "https://api.lemonsqueezy.com"), "/"),
		PaddleAPIKey:              strings.TrimSpace(os.Getenv("PADDLE_API_KEY")),
		PaddlePricePro:            strings.TrimSpace(os.Getenv("PADDLE_PRICE_PRO")),
		PaddlePriceTeam:           strings.TrimSpace(os.Getenv("PADDLE_PRICE_TEAM")),
		PaddleWebhookSecret:       strings.TrimSpace(os.Getenv("PADDLE_WEBHOOK_SECRET")),
		PaddleEnv:                 strings.ToLower(envOr("PADDLE_ENV", "sandbox")),
		PaddleAPIBase:             strings.TrimRight(os.Getenv("PADDLE_API_BASE"), "/"),
		VATRatePercent:            envFloatOr("VAT_RATE", 0),
		AgentCACertPEM:            pemEnv("AGENT_CA_CERT_PEM"),
		AgentCAKeyPEM:             pemEnv("AGENT_CA_KEY_PEM"),
		AgentCACertFile:           strings.TrimSpace(os.Getenv("AGENT_CA_CERT")),
		AgentCAKeyFile:            strings.TrimSpace(os.Getenv("AGENT_CA_KEY")),
		AgentLatestVersion:        strings.TrimSpace(os.Getenv("AGENT_LATEST_VERSION")),
		AgentReleaseBaseURL:       strings.TrimRight(envOr("AGENT_RELEASE_BASE_URL", "https://github.com/shuvo-halder/omeluvo-zone/releases/download"), "/"),
		RateLimitAuthPerMinute:    envIntOr("RATE_LIMIT_AUTH_PER_MINUTE", 30),
		RateLimitAPIPerMinute:     envIntOr("RATE_LIMIT_API_PER_MINUTE", 600),
		TrustedProxies:            strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")),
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

// envFloatOr parses a float env var; unset/invalid/negative -> fallback.
func envFloatOr(key string, fallback float64) float64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || n < 0 {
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

// AllowedOrigins returns the normalized browser-origin allowlist:
// every WEB_ORIGIN entry (comma-separated) plus the origin of
// PanelPublicURL, so a same-origin production deployment works even
// when WEB_ORIGIN was left at a dev default. Entries that are not
// plain http(s) origins are dropped. Empty means nothing was
// configured (only possible when Config is built by hand, since Load
// defaults WEB_ORIGIN); callers then fall back to same-host checks.
func (c Config) AllowedOrigins() []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" || u.User != nil ||
			(u.Scheme != "http" && u.Scheme != "https") ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return
		}
		origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
		if !seen[origin] {
			seen[origin] = true
			out = append(out, origin)
		}
	}
	for _, part := range strings.Split(c.WebOrigin, ",") {
		add(part)
	}
	add(c.PanelPublicURL)
	return out
}

// VATRateBps returns VAT_RATE as basis points (15% -> 1500), clamped
// to a sane 0–100% so a typo cannot create absurd invoices.
func (c Config) VATRateBps() int {
	if c.VATRatePercent <= 0 {
		return 0
	}
	if c.VATRatePercent > 100 {
		return 10000
	}
	return int(c.VATRatePercent*100 + 0.5)
}

// ParseTrustedProxies parses a TRUSTED_PROXIES value (comma-separated IPs
// and/or CIDRs, e.g. "172.28.0.2/32,10.0.0.0/8,::1") into prefixes. A bare
// IP becomes a host prefix (/32 or /128). Empty input trusts nobody.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "/") {
			prefix, err := netip.ParsePrefix(part)
			if err != nil {
				return nil, fmt.Errorf("TRUSTED_PROXIES entry %q: %w", part, err)
			}
			out = append(out, netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()).Masked())
			continue
		}
		addr, err := netip.ParseAddr(part)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXIES entry %q: %w", part, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

// PaddleBaseURL resolves the Paddle Billing API base: explicit
// PADDLE_API_BASE override (tests), else sandbox/production by
// PADDLE_ENV. Unknown env values fall back to sandbox (never charge
// real money on a typo).
func (c Config) PaddleBaseURL() string {
	if c.PaddleAPIBase != "" {
		return c.PaddleAPIBase
	}
	if c.PaddleEnv == "production" {
		return "https://api.paddle.com"
	}
	return "https://sandbox-api.paddle.com"
}
