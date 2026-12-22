package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// --- response shapes ------------------------------------------------------

type userJSON struct {
	ID               string `json:"id"`
	Email            string `json:"email"`
	Name             string `json:"name"`
	Role             string `json:"role"`
	PlanSlug         string `json:"plan_slug"`
	Suspended        bool   `json:"suspended"`
	SuspensionReason string `json:"suspension_reason,omitempty"`
	EmailVerified    bool   `json:"email_verified"`
	TOTPEnabled      bool   `json:"totp_enabled"`
	CreatedAt        string `json:"created_at,omitempty"`
}

func toUserJSON(u store.User, withCreatedAt bool) userJSON {
	out := userJSON{ID: u.ID, Email: u.Email, Name: u.Name, Role: u.Role, PlanSlug: u.PlanSlug, Suspended: u.Suspended(), SuspensionReason: u.SuspensionReason, EmailVerified: u.EmailVerifiedAt != nil, TOTPEnabled: u.TOTPEnabled}
	if withCreatedAt {
		out.CreatedAt = u.CreatedAt.UTC().Format(time.RFC3339)
	}
	return out
}

type nodeJSON struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Status          string         `json:"status"`
	Hostname        string         `json:"hostname"`
	OS              string         `json:"os"`
	Arch            string         `json:"arch"`
	AgentVersion    string         `json:"agent_version"`
	PublicIP        string         `json:"public_ip,omitempty"`
	Capacity        store.Capacity `json:"capacity"`
	LastHeartbeatAt *string        `json:"last_heartbeat_at"`
	CreatedAt       string         `json:"created_at"`
}

func toNodeJSON(n store.Node) nodeJSON {
	out := nodeJSON{
		ID:           n.ID,
		Name:         n.Name,
		Status:       n.Status,
		Hostname:     n.Hostname,
		OS:           n.OS,
		Arch:         n.Arch,
		AgentVersion: n.AgentVersion,
		PublicIP:     n.PublicIP,
		Capacity:     n.Capacity,
		CreatedAt:    n.CreatedAt.UTC().Format(time.RFC3339),
	}
	if n.LastHeartbeatAt != nil {
		ts := n.LastHeartbeatAt.UTC().Format(time.RFC3339)
		out.LastHeartbeatAt = &ts
	}
	return out
}

// --- health ---------------------------------------------------------------

// handleHealth is a deep check: process up + store reachable. Load
// balancers and compose healthchecks key off the HTTP status.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	dbStatus := "ok"
	status := http.StatusOK
	overall := "ok"
	if err := s.store.Ping(); err != nil {
		dbStatus = "error"
		overall = "degraded"
		status = http.StatusServiceUnavailable
		s.logger.Printf("healthz store ping failed: %v", err)
	}
	writeJSON(w, status, map[string]any{
		"status":         overall,
		"service":        "omeluvo-zone-api",
		"version":        Version,
		"database":       dbStatus,
		"uptime_seconds": int(time.Since(s.startedAt).Seconds()),
		"mtls_issuance":  s.ca != nil,
	})
}

// --- auth -----------------------------------------------------------------

type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

type loginRequest struct {
	Email        string `json:"email"`
	Password     string `json:"password"`
	TOTPCode     string `json:"totp_code"`
	RecoveryCode string `json:"recovery_code"`
}

func normalizeEmail(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func validEmail(email string) bool {
	if email == "" || len(email) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(email)
	return err == nil && addr.Address == email && strings.Contains(email, "@")
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	email := normalizeEmail(req.Email)
	name := strings.TrimSpace(req.Name)
	if !validEmail(email) {
		writeError(w, http.StatusBadRequest, "validation_error", "A valid email address is required.")
		return
	}
	if msg := validatePassword(req.Password, email); msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	if name == "" {
		name = strings.SplitN(email, "@", 2)[0]
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create account.")
		return
	}
	user := store.User{
		ID:           auth.NewID(),
		Email:        email,
		Name:         name,
		PasswordHash: hash,
		Role:         store.RoleCustomer,
		PlanSlug:     "free",
		CreatedAt:    time.Now().UTC(),
	}
	if err := s.store.CreateUser(user); err != nil {
		if errors.Is(err, store.ErrEmailTaken) {
			writeError(w, http.StatusConflict, "email_taken", "An account with this email already exists.")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create account.")
		return
	}
	s.audit(user.ID, "auth.register", email)
	s.sendVerificationEmail(user)

	token, err := s.issueSession(w, r, user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create session.")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token": token,
		"user":  toUserJSON(user, false),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	email := normalizeEmail(req.Email)
	user, ok := s.store.UserByEmail(email)
	if !ok || !auth.VerifyPassword(req.Password, user.PasswordHash) {
		s.audit("", "auth.login_failed", email)
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Email or password is incorrect.")
		return
	}
	if code := s.checkSecondFactor(user, req.TOTPCode, req.RecoveryCode); code != "" {
		s.audit(user.ID, "auth.login_totp_failed", email)
		msg := "Enter the 6-digit code from your authenticator app."
		if code == "invalid_totp" {
			msg = "That authenticator or recovery code is not correct."
		}
		writeError(w, http.StatusUnauthorized, code, msg)
		return
	}
	s.audit(user.ID, "auth.login", email)

	token, err := s.issueSession(w, r, user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create session.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		"user":  toUserJSON(user, false),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if token := sessionToken(r); token != "" {
		// Idempotent: revoking an unknown/expired session is still "ok".
		_ = s.store.RevokeSessionByTokenHash(auth.HashToken(token))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- account --------------------------------------------------------------

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	plan, found := s.store.PlanBySlug(user.PlanSlug)
	if !found {
		plan, _ = s.store.PlanBySlug("free")
	}
	nodes := s.store.CountNodesByOwner(user.ID)
	servers := s.store.CountServersByOwner(user.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"user": toUserJSON(user, false),
		"plan": map[string]any{
			"slug":          plan.Slug,
			"name":          plan.Name,
			"node_limit":    plan.NodeLimit,
			"server_limit":  plan.ServerLimit,
			"subuser_limit": plan.SubuserLimit,
		},
		"usage": map[string]any{
			"nodes":        nodes,
			"servers":      servers,
			"node_limit":   plan.NodeLimit,
			"server_limit": plan.ServerLimit,
		},
	})
}

func (s *Server) handlePlans(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"plans": s.store.Plans()})
}

// --- nodes ----------------------------------------------------------------

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	nodes := s.store.ListNodesByOwner(user.ID)
	out := make([]nodeJSON, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, toNodeJSON(n))
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": out, "vps": out})
}

type joinTokenRequest struct {
	Name string `json:"name"`
}

func (s *Server) handleCreateJoinToken(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req joinTokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.requireNotSuspended(w, user) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "My Node"
	}

	plan, found := s.store.PlanBySlug(user.PlanSlug)
	if !found {
		plan, _ = s.store.PlanBySlug("free")
	}
	if s.store.CountNodesByOwner(user.ID) >= plan.NodeLimit {
		writeError(w, http.StatusForbidden, "plan_limit_exceeded",
			fmt.Sprintf("Your %s plan allows %d node(s). Upgrade to connect more servers.", plan.Name, plan.NodeLimit))
		return
	}

	token, err := auth.GenerateToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create join token.")
		return
	}
	now := time.Now().UTC()
	expiresAt := now.Add(s.cfg.JoinTokenTTL)
	if err := s.store.CreateJoinToken(store.JoinToken{
		ID:        auth.NewID(),
		OwnerID:   user.ID,
		NodeName:  name,
		TokenHash: auth.HashToken(token),
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create join token.")
		return
	}
	s.audit(user.ID, "node.join_token_created", name)

	installCommand := fmt.Sprintf(
		"curl -sSL %s/install-agent.sh | sudo bash -s -- --panel %s --token %s",
		s.cfg.PanelPublicURL, s.cfg.PanelPublicURL, token,
	)
	writeJSON(w, http.StatusCreated, map[string]any{
		"join_token":      token,
		"node_name":       name,
		"expires_at":      expiresAt.Format(time.RFC3339),
		"install_command": installCommand,
	})
}

// --- agent ----------------------------------------------------------------

const heartbeatIntervalSeconds = 15

type agentRegisterRequest struct {
	JoinToken    string         `json:"join_token"`
	Hostname     string         `json:"hostname"`
	OS           string         `json:"os"`
	Arch         string         `json:"arch"`
	AgentVersion string         `json:"agent_version"`
	Capacity     store.Capacity `json:"capacity"`
}

func (s *Server) handleAgentRegister(w http.ResponseWriter, r *http.Request) {
	var req agentRegisterRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.JoinToken) == "" {
		writeError(w, http.StatusUnauthorized, "invalid_join_token", "Join token is invalid, expired, or already used.")
		return
	}
	now := time.Now().UTC()
	joinToken, err := s.store.ConsumeJoinToken(auth.HashToken(strings.TrimSpace(req.JoinToken)), now)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid_join_token", "Join token is invalid, expired, or already used.")
		return
	}

	if owner, ok := s.store.UserByID(joinToken.OwnerID); ok && owner.Suspended() {
		writeError(w, http.StatusForbidden, "account_suspended", "This account is suspended. Existing apps keep running; contact support.")
		return
	}
	agentToken, err := auth.GenerateToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not register agent.")
		return
	}
	heartbeat := now
	node := store.Node{
		ID:              auth.NewID(),
		OwnerID:         joinToken.OwnerID,
		Name:            joinToken.NodeName,
		Status:          store.NodeStatusOnline,
		Hostname:        strings.TrimSpace(req.Hostname),
		OS:              strings.TrimSpace(req.OS),
		Arch:            strings.TrimSpace(req.Arch),
		AgentVersion:    strings.TrimSpace(req.AgentVersion),
		Capacity:        req.Capacity,
		AgentTokenHash:  auth.HashToken(agentToken),
		LastHeartbeatAt: &heartbeat,
		PublicIP:        clientIP(r),
		CreatedAt:       now,
	}
	if err := s.store.CreateNode(node); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not register agent.")
		return
	}
	s.audit(joinToken.OwnerID, "agent.register", node.ID+" "+node.Name)

	resp := map[string]any{
		"node_id":                    node.ID,
		"agent_token":                agentToken,
		"heartbeat_interval_seconds": heartbeatIntervalSeconds,
	}
	if issued := s.issueAgentCert(node.ID); issued != nil {
		resp["mtls"] = issued
	}
	writeJSON(w, http.StatusCreated, resp)
}

type agentHeartbeatRequest struct {
	AgentVersion string         `json:"agent_version"`
	Capacity     store.Capacity `json:"capacity"`
}

func (s *Server) handleAgentHeartbeat(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Agent token required.")
		return
	}
	node, ok := s.store.NodeByAgentTokenHash(auth.HashToken(token))
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Agent token is invalid.")
		return
	}
	var req agentHeartbeatRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	now := time.Now().UTC()
	if err := s.store.UpdateNodeHeartbeat(node.ID, strings.TrimSpace(req.AgentVersion), req.Capacity, now); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not record heartbeat.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"server_time": now.Format(time.RFC3339),
	})
}

// clientIP extracts the peer IP (X-Forwarded-For first hop when proxied).
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.Index(xff, ","); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return strings.Trim(host, "[]")
}
