package httpapi

// Personal API keys: oz_live_<random>, shown once, stored as SHA-256.
// Scopes: read (GET only) / write. Keys can never manage keys/webhooks,
// change password/2FA, pay, use host tools, or reach admin routes.

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

const apiKeyPrefix = "oz_live_"
const maxActiveAPIKeys = 10

func generateAPIKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return apiKeyPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func apiKeyJSON(k store.APIKey) map[string]any {
	out := map[string]any{
		"id": k.ID, "name": k.Name, "prefix": k.Prefix, "scopes": k.Scopes,
		"created_at": k.CreatedAt.UTC().Format(time.RFC3339),
		"revoked":    k.RevokedAt != nil,
	}
	if k.LastUsedAt != nil {
		out["last_used_at"] = k.LastUsedAt.UTC().Format(time.RFC3339)
	}
	if k.ExpiresAt != nil {
		out["expires_at"] = k.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return out
}

type createAPIKeyRequest struct {
	Name      string `json:"name"`
	Scopes    string `json:"scopes"`     // read | write (default read)
	ExpiresIn string `json:"expires_in"` // "", "30d", "90d", "365d"
	stepUpFields
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createAPIKeyRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	// Audit #77: verified email + step-up (password, +TOTP when 2FA
	// is enabled) before minting a long-lived credential.
	if !s.requireVerifiedEmail(w, user) {
		return
	}
	if !s.requireStepUp(w, r, user, req.stepUpFields, "api_key_create") {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 64 {
		writeError(w, http.StatusBadRequest, "validation_error", "Key name is required (max 64 chars).")
		return
	}
	scopes := strings.TrimSpace(req.Scopes)
	if scopes == "" {
		scopes = store.APIKeyScopeRead
	}
	if scopes != store.APIKeyScopeRead && scopes != store.APIKeyScopeWrite {
		writeError(w, http.StatusBadRequest, "validation_error", "Scopes must be \"read\" or \"write\".")
		return
	}
	now := time.Now().UTC()
	var expiresAt *time.Time
	switch strings.TrimSpace(req.ExpiresIn) {
	case "", "never":
	case "30d", "90d", "365d":
		days := map[string]int{"30d": 30, "90d": 90, "365d": 365}[req.ExpiresIn]
		t := now.AddDate(0, 0, days)
		expiresAt = &t
	default:
		writeError(w, http.StatusBadRequest, "validation_error", "expires_in must be 30d, 90d, 365d or empty.")
		return
	}
	active := 0
	for _, k := range s.store.ListAPIKeysByUser(user.ID) {
		if k.Active(now) {
			active++
		}
	}
	if active >= maxActiveAPIKeys {
		writeError(w, http.StatusForbidden, "plan_limit_exceeded",
			"You already have 10 active API keys. Revoke one first.")
		return
	}
	plain, err := generateAPIKey()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create API key.")
		return
	}
	key := store.APIKey{
		ID: auth.NewID(), UserID: user.ID, Name: name,
		KeyHash: auth.HashToken(plain), Prefix: plain[:len(apiKeyPrefix)+6],
		Scopes: scopes, ExpiresAt: expiresAt, CreatedAt: now,
	}
	if err := s.store.CreateAPIKey(key); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create API key.")
		return
	}
	s.audit(user.ID, "api_key.create", key.ID+" "+name+" scopes="+scopes)
	out := apiKeyJSON(key)
	out["key"] = plain // shown once, never stored
	writeJSON(w, http.StatusCreated, map[string]any{"api_key": out})
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, k := range s.store.ListAPIKeysByUser(user.ID) {
		out = append(out, apiKeyJSON(k))
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_keys": out})
}

func (s *Server) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !s.store.RevokeAPIKey(user.ID, id, time.Now().UTC()) {
		writeError(w, http.StatusNotFound, "not_found", "API key not found.")
		return
	}
	s.audit(user.ID, "api_key.revoke", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// apiKeyForbiddenPath reports routes an API key must never reach, even
// with write scope: account security, key/webhook management, billing
// mutations, admin, host tools (root shell/exec), agent credentials,
// storage/alert secrets, WS tickets and team management.
func apiKeyForbiddenPath(path string) bool {
	for _, prefix := range []string{
		"/api/v1/auth/", "/api/v1/admin/", "/api/v1/api-keys",
		"/api/v1/webhooks", "/api/v1/ws-ticket", "/api/v1/team",
		"/api/v1/settings/", "/api/v1/billing/checkout",
		"/api/v1/billing/cancel", "/api/v1/billing/downgrade",
		"/api/v1/billing/mock", "/api/v1/nodes/join-token",
		"/api/v1/activity",
	} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	// Backup download (audit #77): archives contain the app's data
	// and secrets; no API key scope may export them — panel session
	// only, like host tools.
	if strings.Contains(path, "/backups/") && strings.HasSuffix(path, "/download") {
		return true
	}
	return strings.Contains(path, "/host") ||
		strings.Contains(path, "/agent-token/") ||
		strings.Contains(path, "/agent-update")
}

// isAPIKeyAuth reports whether the request authenticated (or is
// attempting to) with an API key rather than a panel session.
func isAPIKeyAuth(r *http.Request) bool {
	return strings.HasPrefix(bearerToken(r), apiKeyPrefix)
}

// authenticateAPIKey resolves an oz_live_ bearer token. Returns
// (user, true) on success; writes the error and returns false otherwise.
func (s *Server) authenticateAPIKey(w http.ResponseWriter, r *http.Request, token string) (store.User, bool) {
	key, ok := s.store.APIKeyByHash(auth.HashToken(token))
	now := time.Now().UTC()
	if !ok || !key.Active(now) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "API key is invalid, expired or revoked.")
		return store.User{}, false
	}
	if apiKeyForbiddenPath(r.URL.Path) ||
		(r.URL.Path == "/api/v1/me" && r.Method != http.MethodGet) {
		writeError(w, http.StatusForbidden, "api_key_forbidden",
			"This endpoint requires a panel session; API keys cannot use it.")
		return store.User{}, false
	}
	if key.Scopes == store.APIKeyScopeRead && r.Method != http.MethodGet {
		writeError(w, http.StatusForbidden, "api_key_forbidden",
			"This API key is read-only. Create a write-scoped key for changes.")
		return store.User{}, false
	}
	user, ok := s.store.UserByID(key.UserID)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "API key is invalid, expired or revoked.")
		return store.User{}, false
	}
	// Audit #77: suspension must cut API-key access too, not only
	// panel creation actions. The key itself is left intact so
	// unsuspending restores it.
	if user.Suspended() {
		writeError(w, http.StatusForbidden, "account_suspended",
			"This account is suspended. API keys are disabled until it is reinstated; contact support.")
		return store.User{}, false
	}
	if key.LastUsedAt == nil || now.Sub(*key.LastUsedAt) > time.Minute {
		s.store.TouchAPIKey(key.ID, now)
	}
	return user, true
}
