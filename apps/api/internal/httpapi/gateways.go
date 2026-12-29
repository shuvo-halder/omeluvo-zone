package httpapi

// Payment gateway settings: admin UI (DB) overrides env, like SMTP.
// Stored as JSON under the "gateways" settings key; secret fields are
// AES-256-GCM encrypted (encryptSecret) and never returned — the admin
// view exposes only non-secret values plus *_set booleans. Effective
// config is resolved per request (DB field wins when non-empty), so
// saving in Admin → Settings takes effect immediately, no restart.

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/omeluvo-zone/api/internal/billing"
	"github.com/omeluvo-zone/api/internal/config"
)

const gatewaysSettingKey = "gateways"

// gatewayField describes one configurable field. apply writes the
// effective value into cfg; read returns the env/effective value.
type gatewayField struct {
	key    string // request/view key, e.g. "stripe_secret_key"
	secret bool
	apply  func(cfg *config.Config, v string)
	read   func(cfg config.Config) string
}

type gatewaySpec struct {
	name   string
	fields []gatewayField
}

var gatewaySpecs = []gatewaySpec{
	{"stripe", []gatewayField{
		{"stripe_secret_key", true, func(c *config.Config, v string) { c.StripeSecretKey = v }, func(c config.Config) string { return c.StripeSecretKey }},
		{"stripe_webhook_secret", true, func(c *config.Config, v string) { c.StripeWebhookSecret = v }, func(c config.Config) string { return c.StripeWebhookSecret }},
	}},
	{"bkash", []gatewayField{
		{"bkash_username", false, func(c *config.Config, v string) { c.BkashUsername = v }, func(c config.Config) string { return c.BkashUsername }},
		{"bkash_password", true, func(c *config.Config, v string) { c.BkashPassword = v }, func(c config.Config) string { return c.BkashPassword }},
		{"bkash_app_key", false, func(c *config.Config, v string) { c.BkashAppKey = v }, func(c config.Config) string { return c.BkashAppKey }},
		{"bkash_app_secret", true, func(c *config.Config, v string) { c.BkashAppSecret = v }, func(c config.Config) string { return c.BkashAppSecret }},
		{"bkash_base_url", false, func(c *config.Config, v string) { c.BkashBaseURL = v }, func(c config.Config) string { return c.BkashBaseURL }},
	}},
	{"nagad", []gatewayField{
		{"nagad_merchant_id", false, func(c *config.Config, v string) { c.NagadMerchantID = v }, func(c config.Config) string { return c.NagadMerchantID }},
		{"nagad_public_key_pem", true, func(c *config.Config, v string) { c.NagadPublicKeyPEM = v }, func(c config.Config) string { return c.NagadPublicKeyPEM }},
		{"nagad_private_key_pem", true, func(c *config.Config, v string) { c.NagadPrivateKeyPEM = v }, func(c config.Config) string { return c.NagadPrivateKeyPEM }},
		{"nagad_base_url", false, func(c *config.Config, v string) { c.NagadBaseURL = v }, func(c config.Config) string { return c.NagadBaseURL }},
	}},
	{"lemonsqueezy", []gatewayField{
		{"lemonsqueezy_api_key", true, func(c *config.Config, v string) { c.LemonSqueezyAPIKey = v }, func(c config.Config) string { return c.LemonSqueezyAPIKey }},
		{"lemonsqueezy_store_id", false, func(c *config.Config, v string) { c.LemonSqueezyStoreID = v }, func(c config.Config) string { return c.LemonSqueezyStoreID }},
		{"lemonsqueezy_variant_pro", false, func(c *config.Config, v string) { c.LemonSqueezyVariantPro = v }, func(c config.Config) string { return c.LemonSqueezyVariantPro }},
		{"lemonsqueezy_variant_team", false, func(c *config.Config, v string) { c.LemonSqueezyVariantTeam = v }, func(c config.Config) string { return c.LemonSqueezyVariantTeam }},
		{"lemonsqueezy_webhook_secret", true, func(c *config.Config, v string) { c.LemonSqueezyWebhookSecret = v }, func(c config.Config) string { return c.LemonSqueezyWebhookSecret }},
	}},
	{"paddle", []gatewayField{
		{"paddle_api_key", true, func(c *config.Config, v string) { c.PaddleAPIKey = v }, func(c config.Config) string { return c.PaddleAPIKey }},
		{"paddle_price_pro", false, func(c *config.Config, v string) { c.PaddlePricePro = v }, func(c config.Config) string { return c.PaddlePricePro }},
		{"paddle_price_team", false, func(c *config.Config, v string) { c.PaddlePriceTeam = v }, func(c config.Config) string { return c.PaddlePriceTeam }},
		{"paddle_webhook_secret", true, func(c *config.Config, v string) { c.PaddleWebhookSecret = v }, func(c config.Config) string { return c.PaddleWebhookSecret }},
		{"paddle_env", false, func(c *config.Config, v string) { c.PaddleEnv = v }, func(c config.Config) string { return c.PaddleEnv }},
	}},
}

func gatewayFieldByKey(key string) (gatewayField, bool) {
	for _, spec := range gatewaySpecs {
		for _, f := range spec.fields {
			if f.key == key {
				return f, true
			}
		}
	}
	return gatewayField{}, false
}

// dbGatewaySettings returns the stored map (secret values still
// encrypted) and whether any DB settings exist.
func (s *Server) dbGatewaySettings() (map[string]string, bool) {
	if s.store == nil {
		return nil, false
	}
	raw, ok := s.store.GetSetting(gatewaysSettingKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var v map[string]string
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		if s.logger != nil {
			s.logger.Printf("gateway settings in DB are unreadable: %v", err)
		}
		return nil, false
	}
	return v, len(v) > 0
}

// effectiveGatewayConfig = env config with DB fields overriding
// per-field when set. A decrypt failure leaves that field at its env
// value and is logged (never silently treated as configured).
func (s *Server) effectiveGatewayConfig() config.Config {
	cfg := s.cfg
	stored, ok := s.dbGatewaySettings()
	if !ok {
		return cfg
	}
	for key, raw := range stored {
		f, known := gatewayFieldByKey(key)
		if !known || strings.TrimSpace(raw) == "" {
			continue
		}
		v := raw
		if f.secret {
			plain, err := s.decryptSecret(raw)
			if err != nil {
				if s.logger != nil {
					s.logger.Printf("gateway setting %s cannot be decrypted: %v", key, err)
				}
				continue
			}
			v = plain
		}
		f.apply(&cfg, v)
	}
	return cfg
}

// gatewayRegistry rebuilds adapters from the effective config so
// admin-UI credential changes apply without a restart.
func (s *Server) gatewayRegistry() *billing.Registry {
	return billing.NewRegistry(s.effectiveGatewayConfig(), nil)
}

func (s *Server) gatewaysView() map[string]any {
	eff := s.effectiveGatewayConfig()
	stored, hasDB := s.dbGatewaySettings()
	statusByName := map[string]billing.Status{}
	for _, st := range billing.NewRegistry(eff, nil).Statuses() {
		statusByName[st.Name] = st
	}
	gateways := make([]map[string]any, 0, len(gatewaySpecs))
	for _, spec := range gatewaySpecs {
		fields := map[string]any{}
		source := "none"
		for _, f := range spec.fields {
			if _, inDB := stored[f.key]; inDB && strings.TrimSpace(stored[f.key]) != "" {
				source = "db"
			}
			if f.secret {
				fields[f.key+"_set"] = f.read(eff) != ""
			} else {
				fields[f.key] = f.read(eff)
			}
		}
		if source == "none" {
			// Any env value at all counts as env-sourced.
			for _, f := range spec.fields {
				if f.read(s.cfg) != "" {
					source = "env"
					break
				}
			}
		}
		st := statusByName[spec.name]
		gateways = append(gateways, map[string]any{
			"name": spec.name, "currency": st.Currency,
			"configured": st.Configured, "source": source, "fields": fields,
		})
	}
	return map[string]any{
		"gateways":  gateways,
		"has_panel": hasDB,
		"webhook_urls": map[string]any{
			"stripe":         s.cfg.APIPublicURL + "/api/v1/webhooks/stripe",
			"lemonsqueezy":   s.cfg.APIPublicURL + "/api/v1/webhooks/lemonsqueezy",
			"paddle":         s.cfg.APIPublicURL + "/api/v1/webhooks/paddle",
			"bkash_callback": s.cfg.APIPublicURL + "/api/v1/billing/bkash/callback",
			"nagad_callback": s.cfg.APIPublicURL + "/api/v1/billing/nagad/callback",
		},
	}
}

func (s *Server) handleAdminGetGateways(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.gatewaysView())
}

type gatewaysRequest struct {
	Fields map[string]string `json:"fields"`
	Clear  bool              `json:"clear"`
}

func (s *Server) handleAdminUpdateGateways(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req gatewaysRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Clear {
		s.clearGatewaySettings(w, admin.ID)
		return
	}
	stored, _ := s.dbGatewaySettings()
	if stored == nil {
		stored = map[string]string{}
	}
	changed := []string{}
	for key, value := range req.Fields {
		f, known := gatewayFieldByKey(key)
		if !known {
			writeError(w, http.StatusBadRequest, "unknown_gateway_field", "Unknown gateway field: "+key)
			return
		}
		v := strings.TrimSpace(value)
		if key == "paddle_env" && v != "" && v != "sandbox" && v != "production" {
			writeError(w, http.StatusBadRequest, "invalid_paddle_env", "Paddle env must be sandbox or production.")
			return
		}
		if strings.HasSuffix(key, "_base_url") && v != "" {
			// #80: gateway credentials are sent to this base URL,
			// so plain http is only allowed for loopback dev.
			if !validGatewayBaseURL(v) {
				writeError(w, http.StatusBadRequest, "invalid_base_url",
					key+" must be an https:// URL (http:// only for loopback dev)")
				return
			}
			v = strings.TrimRight(v, "/")
		}
		if strings.HasSuffix(key, "_pem") {
			v = strings.ReplaceAll(v, `\n`, "\n")
		}
		if f.secret {
			if v == "" {
				continue // blank keeps the saved secret
			}
			enc, err := s.encryptSecret(v)
			if err != nil {
				s.internalError(w, http.StatusInternalServerError, "encrypt_failed", "Could not store the secret. Check the server encryption key configuration.", err)
				return
			}
			stored[key] = enc
		} else if v == "" {
			delete(stored, key) // blank non-secret falls back to env
		} else {
			stored[key] = v
		}
		changed = append(changed, key)
	}
	raw, _ := json.Marshal(stored)
	if err := s.store.SetSetting(gatewaysSettingKey, string(raw)); err != nil {
		writeError(w, http.StatusInternalServerError, "store_failed", "Could not save gateway settings.")
		return
	}
	// Audit field names only — never values.
	s.audit(admin.ID, "admin.gateways_update", strings.Join(changed, ","))
	writeJSON(w, http.StatusOK, s.gatewaysView())
}

func (s *Server) clearGatewaySettings(w http.ResponseWriter, adminID string) {
	if err := s.store.DeleteSetting(gatewaysSettingKey); err != nil {
		writeError(w, http.StatusInternalServerError, "store_failed", "Could not clear gateway settings.")
		return
	}
	s.audit(adminID, "admin.gateways_update", "cleared")
	writeJSON(w, http.StatusOK, s.gatewaysView())
}

func (s *Server) handleAdminDeleteGateways(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	s.clearGatewaySettings(w, admin.ID)
}

// validGatewayBaseURL reports whether v is a safe gateway API base
// URL: https anywhere, http only on loopback (local dev/mock), no
// embedded credentials, query, or fragment.
func validGatewayBaseURL(v string) bool {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		host := strings.ToLower(u.Hostname())
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return true
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	}
	return false
}
