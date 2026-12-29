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
	ID           string `json:"id"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	Hostname     string `json:"hostname"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	AgentVersion string `json:"agent_version"`
	// LatestAgentVersion is AGENT_LATEST_VERSION ("" = panel doesn't
	// know); AgentUpdateAvailable compares it with AgentVersion.
	LatestAgentVersion   string         `json:"latest_agent_version,omitempty"`
	AgentUpdateAvailable bool           `json:"agent_update_available"`
	PublicIP             string         `json:"public_ip,omitempty"`
	Capacity             store.Capacity `json:"capacity"`
	LastHeartbeatAt      *string        `json:"last_heartbeat_at"`
	// AgentTokenRevoked: owner revoked the agent credential (audit #8);
	// the agent cannot connect until rotate/re-join.
	AgentTokenRevoked bool   `json:"agent_token_revoked"`
	OwnerID           string `json:"owner_id"`
	Shared            bool   `json:"shared"` // team-shared VPS (audit #11)
	HostToolsEnabled  bool   `json:"host_tools_enabled"`
	Role              string `json:"role"` // caller's role on the owner account
	CreatedAt         string `json:"created_at"`
}

func toNodeJSON(n store.Node) nodeJSON {
	out := nodeJSON{
		ID:                n.ID,
		Name:              n.Name,
		Status:            n.Status,
		Hostname:          n.Hostname,
		OS:                n.OS,
		Arch:              n.Arch,
		AgentVersion:      n.AgentVersion,
		PublicIP:          n.PublicIP,
		Capacity:          n.Capacity,
		CreatedAt:         n.CreatedAt.UTC().Format(time.RFC3339),
		AgentTokenRevoked: n.AgentTokenHash == "",
		OwnerID:           n.OwnerID,
		Role:              store.TeamRoleOwner,
		HostToolsEnabled:  n.HostToolsEnabled,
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
		"status":          overall,
		"service":         "omeluvo-zone-api",
		"version":         Version,
		"database":        dbStatus,
		"uptime_seconds":  int(time.Since(s.startedAt).Seconds()),
		"mtls_issuance":   s.ca != nil,
		"smtp_configured": s.smtpConfigured(),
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
	now := time.Now().UTC()
	// Per-account backoff (audit #69) on top of the per-IP limiter.
	// Keyed by email whether or not the account exists.
	if wait := s.loginGuard.retryAfter(email, now); wait > 0 {
		s.audit("", "auth.login_locked", email+" ip="+s.clientIP(r))
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "login_locked",
			"Too many failed login attempts for this account. Wait and try again.")
		return
	}
	user, ok := s.store.UserByEmail(email)
	// Constant-time-ish: unknown accounts verify against a dummy hash
	// so response timing does not reveal whether the email exists.
	hash := auth.DummyPasswordHash
	if ok {
		hash = user.PasswordHash
	}
	if !auth.VerifyPassword(req.Password, hash) || !ok {
		s.loginGuard.recordFailure(email, now)
		actor := ""
		if ok {
			actor = user.ID
		}
		s.audit(actor, "auth.login_failed", email+" ip="+s.clientIP(r))
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Email or password is incorrect.")
		return
	}
	if code := s.checkSecondFactor(user, req.TOTPCode, req.RecoveryCode); code != "" {
		// totp_required is the normal first step of the 2FA UI flow,
		// not a failure; a wrong/replayed code counts toward backoff.
		if code == "invalid_totp" {
			s.loginGuard.recordFailure(email, now)
		}
		s.audit(user.ID, "auth.login_totp_failed", email+" ip="+s.clientIP(r)+" code="+code)
		msg := "Enter the 6-digit code from your authenticator app."
		if code == "invalid_totp" {
			msg = "That authenticator or recovery code is not correct."
		}
		writeError(w, http.StatusUnauthorized, code, msg)
		return
	}
	s.loginGuard.recordSuccess(email)
	s.audit(user.ID, "auth.login", email+" ip="+s.clientIP(r))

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
	subusers := s.store.CountTeamMembers(user.ID)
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
			"nodes":         nodes,
			"servers":       servers,
			"subusers":      subusers,
			"node_limit":    plan.NodeLimit,
			"server_limit":  plan.ServerLimit,
			"subuser_limit": plan.SubuserLimit,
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
	// Shared VPS from accounts the caller is a team member of (#11).
	for _, m := range s.store.TeamMemberships(user.ID) {
		nodes = append(nodes, s.store.ListNodesByOwner(m.OwnerID)...)
	}
	out := make([]nodeJSON, 0, len(nodes))
	for _, n := range nodes {
		item := s.nodeJSONFor(n)
		if role, ok := s.teamRole(user, n.OwnerID); ok {
			item.Role = role
			item.Shared = role != store.TeamRoleOwner
		}
		out = append(out, item)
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
	// Audit #77: join tokens attach a VPS to the account; require a
	// verified email first.
	if !s.requireVerifiedEmail(w, user) {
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
	agentToken, err := auth.GenerateToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not register agent.")
		return
	}
	now := time.Now().UTC()
	heartbeat := now
	node := store.Node{
		ID:              auth.NewID(),
		Status:          store.NodeStatusOnline,
		Hostname:        strings.TrimSpace(req.Hostname),
		OS:              strings.TrimSpace(req.OS),
		Arch:            strings.TrimSpace(req.Arch),
		AgentVersion:    strings.TrimSpace(req.AgentVersion),
		Capacity:        req.Capacity,
		AgentTokenHash:  auth.HashToken(agentToken),
		LastHeartbeatAt: &heartbeat,
		PublicIP:        s.clientIP(r),
		CreatedAt:       now,
	}
	// Atomic in the store: token validation + suspension/plan-limit
	// re-check + token consumption + node creation. The limit was also
	// checked when the token was minted, but several tokens can be
	// minted at 0 nodes — registration is where it must hold. On
	// limit/suspension rejection the token is NOT burned, so the same
	// install command works after an upgrade/unsuspension.
	joinToken, plan, err := s.store.RegisterNodeFromJoinToken(
		auth.HashToken(strings.TrimSpace(req.JoinToken)), now, node)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidJoinToken):
			writeError(w, http.StatusUnauthorized, "invalid_join_token", "Join token is invalid, expired, or already used.")
		case errors.Is(err, store.ErrAccountSuspended):
			writeError(w, http.StatusForbidden, "account_suspended", "This account is suspended. Existing apps keep running; contact support.")
		case errors.Is(err, store.ErrPlanLimitExceeded):
			s.audit(joinToken.OwnerID, "agent.register_plan_limit", plan.Slug)
			writeError(w, http.StatusForbidden, "plan_limit_exceeded",
				fmt.Sprintf("Your %s plan allows %d node(s) and that limit is already reached. Upgrade or remove a node, then re-run the same install command — this join token was not used.", plan.Name, plan.NodeLimit))
		default:
			s.logger.Printf("agent register: %v", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "Could not register agent.")
		}
		return
	}
	node.OwnerID = joinToken.OwnerID
	node.Name = joinToken.NodeName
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
	node, _, ok := s.authenticateAgent(w, r)
	if !ok {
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
