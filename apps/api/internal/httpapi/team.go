package httpapi

// Team members / subusers (audit #11).
//
// Single-owner-account model: nodes/apps belong to one owner account;
// team members (other panel accounts) get a role over ALL of that
// owner's VPS/apps:
//
//	viewer  read-only: list/detail, stats, metrics, console log stream
//	        (no console input), file list/read/download, backup list.
//	        Env values are redacted.
//	member  viewer + operate: power, console input, terminal, file
//	        writes, backups create/restore/download, backup schedules,
//	        cron, domains, env, public port.
//	admin   member + create/delete apps on the owner's VPS, host tools
//	        (audit #12), and team management for member/viewer roles
//	        only (cannot grant/remove admin, cannot touch the owner).
//	owner   everything, and ONLY the owner: billing, join tokens,
//	        agent-token rotate/revoke, storage/alert settings, granting
//	        or removing admins, and their own password/2FA (those
//	        endpoints always act on the caller's own account, so a team
//	        role can never reach the owner's billing or credentials).
//
// Non-members get 404 for another account's resources (no ID probing);
// members with an insufficient role get 403. Plan subuser_limit is
// enforced at invite (members+pending) and at accept (members). On
// downgrade existing members keep access; new invites/accepts are
// refused until the count is under the limit (no data loss).

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

const teamInviteTTL = 7 * 24 * time.Hour

func teamRoleRank(role string) int {
	switch role {
	case store.TeamRoleViewer:
		return 1
	case store.TeamRoleMember:
		return 2
	case store.TeamRoleAdmin:
		return 3
	case store.TeamRoleOwner:
		return 4
	}
	return 0
}

// teamRole resolves actor's role on ownerID's account ("owner" for the
// owner themself). ok=false means no relationship at all.
func (s *Server) teamRole(actor store.User, ownerID string) (string, bool) {
	if actor.ID == ownerID {
		return store.TeamRoleOwner, true
	}
	m, ok := s.store.TeamMemberFor(ownerID, actor.ID)
	if !ok {
		return "", false
	}
	return m.Role, true
}

// requireRole writes 403 when role is below min. Callers resolve access
// first (404 for non-members), so a 403 here only reveals what the
// member already knows: the resource exists and their role is too low.
func requireRole(w http.ResponseWriter, role, min string) bool {
	if teamRoleRank(role) >= teamRoleRank(min) {
		return true
	}
	writeError(w, http.StatusForbidden, "forbidden_role",
		fmt.Sprintf("This action needs the %s role or higher on the owner's account (you are %s).", min, role))
	return false
}

// accessibleServer authenticates and resolves {id} as an app the actor
// owns or is a team member of, requiring at least minRole.
func (s *Server) accessibleServer(w http.ResponseWriter, r *http.Request, minRole string) (store.User, store.Server, string, bool) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return store.User{}, store.Server{}, "", false
	}
	srv, found := s.store.ServerByID(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "App not found.")
		return store.User{}, store.Server{}, "", false
	}
	role, related := s.teamRole(user, srv.OwnerID)
	if !related {
		writeError(w, http.StatusNotFound, "not_found", "App not found.")
		return store.User{}, store.Server{}, "", false
	}
	if !requireRole(w, role, minRole) {
		return store.User{}, store.Server{}, "", false
	}
	return user, srv, role, true
}

// accessibleNode is accessibleServer for a VPS/node {id}.
func (s *Server) accessibleNode(w http.ResponseWriter, r *http.Request, minRole string) (store.User, store.Node, string, bool) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return store.User{}, store.Node{}, "", false
	}
	node, found := s.store.NodeByID(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return store.User{}, store.Node{}, "", false
	}
	role, related := s.teamRole(user, node.OwnerID)
	if !related {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return store.User{}, store.Node{}, "", false
	}
	if !requireRole(w, role, minRole) {
		return store.User{}, store.Node{}, "", false
	}
	return user, node, role, true
}

// planFor returns the user's plan, falling back to free.
func (s *Server) planFor(user store.User) store.Plan {
	plan, found := s.store.PlanBySlug(user.PlanSlug)
	if !found {
		plan, _ = s.store.PlanBySlug("free")
	}
	return plan
}

// --- team management --------------------------------------------------------

// teamManager resolves the target owner account (owner_id query/body,
// default: the actor) and requires owner-or-admin on it. Non-related
// actors get 404; member/viewer get 403.
func (s *Server) teamManager(w http.ResponseWriter, actor store.User, ownerID string) (store.User, string, bool) {
	if ownerID == "" {
		ownerID = actor.ID
	}
	owner, found := s.store.UserByID(ownerID)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "Account not found.")
		return store.User{}, "", false
	}
	role, related := s.teamRole(actor, ownerID)
	if !related {
		writeError(w, http.StatusNotFound, "not_found", "Account not found.")
		return store.User{}, "", false
	}
	if !requireRole(w, role, store.TeamRoleAdmin) {
		return store.User{}, "", false
	}
	return owner, role, true
}

func teamMemberJSON(m store.TeamMember) map[string]any {
	return map[string]any{
		"id": m.ID, "owner_id": m.OwnerID, "user_id": m.UserID,
		"email": m.Email, "name": m.Name, "role": m.Role,
		"created_at": m.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func teamInviteJSON(inv store.TeamInvite) map[string]any {
	return map[string]any{
		"id": inv.ID, "owner_id": inv.OwnerID, "email": inv.Email,
		"role": inv.Role, "expires_at": inv.ExpiresAt.UTC().Format(time.RFC3339),
		"created_at": inv.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// handleListTeam: GET /api/v1/team[?owner_id=]
func (s *Server) handleListTeam(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	owner, role, ok := s.teamManager(w, actor, r.URL.Query().Get("owner_id"))
	if !ok {
		return
	}
	members := []map[string]any{}
	for _, m := range s.store.ListTeamMembers(owner.ID) {
		members = append(members, teamMemberJSON(m))
	}
	invites := []map[string]any{}
	for _, inv := range s.store.ListTeamInvites(owner.ID, time.Now().UTC()) {
		invites = append(invites, teamInviteJSON(inv))
	}
	plan := s.planFor(owner)
	writeJSON(w, http.StatusOK, map[string]any{
		"owner_id": owner.ID, "owner_email": owner.Email, "your_role": role,
		"members": members, "invites": invites,
		"subuser_limit": plan.SubuserLimit,
		"subuser_count": len(members) + len(invites),
	})
}

// handleTeamMemberships: GET /api/v1/team/memberships — accounts the
// caller is a member of (shared resources also appear in list endpoints).
func (s *Server) handleTeamMemberships(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, m := range s.store.TeamMemberships(actor.ID) {
		item := teamMemberJSON(m)
		if owner, found := s.store.UserByID(m.OwnerID); found {
			item["owner_email"] = owner.Email
			item["owner_name"] = owner.Name
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"memberships": out})
}

type teamInviteRequest struct {
	Email   string `json:"email"`
	Role    string `json:"role"`
	OwnerID string `json:"owner_id"`
	stepUpFields
}

// handleCreateTeamInvite: POST /api/v1/team/invites
func (s *Server) handleCreateTeamInvite(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req teamInviteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.requireNotSuspended(w, actor) {
		return
	}
	// Audit #77: inviting team members requires a verified email.
	if !s.requireVerifiedEmail(w, actor) {
		return
	}
	owner, actorRole, ok := s.teamManager(w, actor, req.OwnerID)
	if !ok {
		return
	}
	email := normalizeEmail(req.Email)
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role == "" {
		role = store.TeamRoleMember
	}
	if !validEmail(email) {
		writeError(w, http.StatusBadRequest, "validation_error", "A valid invitee email is required.")
		return
	}
	if !store.ValidTeamRole(role) {
		writeError(w, http.StatusBadRequest, "validation_error", "role must be admin, member or viewer.")
		return
	}
	// Admins manage member/viewer only; granting admin is owner-only.
	if role == store.TeamRoleAdmin && actorRole != store.TeamRoleOwner {
		writeError(w, http.StatusForbidden, "forbidden_role", "Only the account owner can grant the admin role.")
		return
	}
	// Audit #77: granting admin (host shell over the account's VPS)
	// is step-up gated.
	if role == store.TeamRoleAdmin &&
		!s.requireStepUp(w, r, actor, req.stepUpFields, "team_invite_admin") {
		return
	}
	if strings.EqualFold(email, owner.Email) {
		writeError(w, http.StatusBadRequest, "validation_error", "That email is the account owner.")
		return
	}
	token, err := auth.GenerateToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create invite.")
		return
	}
	now := time.Now().UTC()
	inv := store.TeamInvite{
		ID: auth.NewID(), OwnerID: owner.ID, Email: email, Role: role,
		TokenHash: auth.HashToken(token), InvitedBy: actor.ID,
		ExpiresAt: now.Add(teamInviteTTL), CreatedAt: now,
	}
	plan := s.planFor(owner)
	switch err := s.store.CreateTeamInvite(inv, plan.SubuserLimit, now); {
	case errors.Is(err, store.ErrTeamLimitExceeded):
		writeError(w, http.StatusForbidden, "plan_limit_exceeded",
			fmt.Sprintf("The owner's %s plan allows %d team member(s) including pending invites. Remove a member or upgrade.", plan.Name, plan.SubuserLimit))
		return
	case errors.Is(err, store.ErrTeamMemberExists):
		writeError(w, http.StatusConflict, "team_member_exists", "That email is already a team member or has a pending invite.")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create invite.")
		return
	}
	s.audit(actor.ID, "team.invite_created", owner.ID+" "+email+" role="+role)
	s.sendTeamInviteEmail(owner, inv, token)
	writeJSON(w, http.StatusCreated, map[string]any{"invite": teamInviteJSON(inv)})
}

// sendTeamInviteEmail delivers the accept link via SMTP when configured
// (or the injected test mailer); without SMTP the link is dev-logged
// only, and in production only the misconfiguration is logged — the
// password-reset pattern.
func (s *Server) sendTeamInviteEmail(owner store.User, inv store.TeamInvite, token string) {
	link := s.cfg.PanelPublicURL + "/accept-invite?token=" + url.QueryEscape(token)
	body := fmt.Sprintf("You have been invited to join %s's Omeluvo Zone account as %s.\n\n"+
		"Register or log in with this email address (%s), then accept the invite:\n%s\n\n"+
		"The link expires in 7 days and can be used once. If you did not expect this, ignore this email.\n",
		owner.Email, inv.Role, inv.Email, link)
	subject := "You are invited to an Omeluvo Zone account"
	switch {
	case s.mailer != nil:
		if err := s.mailer(inv.Email, subject, body); err != nil {
			s.logger.Printf("send team invite email to %s: %v", inv.Email, err)
		}
	case !s.smtpConfigured():
		if s.cfg.IsProduction() {
			s.logger.Printf("team invite for %s created but SMTP is unset; invite email cannot be sent (configure SMTP in Admin → Settings)", inv.Email)
			return
		}
		s.logger.Printf("team invite for %s (SMTP unset, dev link): %s", inv.Email, link)
	default:
		if err := s.sendEmail(inv.Email, subject, body); err != nil {
			s.logger.Printf("send team invite email to %s: %v", inv.Email, err)
		}
	}
}

// handleAcceptTeamInvite: POST /api/v1/team/invites/accept {token}
// The caller must be logged in with the invited email.
func (s *Server) handleAcceptTeamInvite(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.requireNotSuspended(w, actor) {
		return
	}
	// #55: registration alone does not prove ownership of the invited
	// email — an attacker could register the invited address first.
	// Require a verified email before the invite can be accepted; the
	// token is not burned, so verifying then retrying works.
	if actor.EmailVerifiedAt == nil {
		writeError(w, http.StatusForbidden, "email_not_verified",
			"Verify your email address first (check your inbox for the verification link), then accept the invite again.")
		return
	}
	// The limit depends on the (unknown until lookup) owner's plan, so
	// peek via pending invites is not possible by token; instead try
	// with the invite owner's limit by resolving through a store probe:
	// AcceptTeamInvite validates everything atomically, but needs the
	// limit up front. We resolve the owner by scanning is not an API —
	// so the store call below uses a limit resolved from a first pass
	// with limit 0 semantics avoided: see acceptTeamInvite helper.
	member, err := s.acceptTeamInvite(actor, strings.TrimSpace(req.Token))
	switch {
	case errors.Is(err, store.ErrInvalidTeamInvite):
		writeError(w, http.StatusBadRequest, "invalid_invite",
			"Invite link is invalid, expired, already used, or was sent to a different email. Log in with the invited email and try again.")
		return
	case errors.Is(err, store.ErrTeamMemberExists):
		writeError(w, http.StatusConflict, "team_member_exists", "You are already a member of that account.")
		return
	case errors.Is(err, store.ErrTeamLimitExceeded):
		writeError(w, http.StatusForbidden, "plan_limit_exceeded",
			"The owner's plan team limit is full. Ask the owner to remove a member or upgrade, then use the same link again.")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not accept invite.")
		return
	}
	s.audit(actor.ID, "team.invite_accepted", member.OwnerID+" role="+member.Role)
	out := teamMemberJSON(member)
	if owner, found := s.store.UserByID(member.OwnerID); found {
		out["owner_email"] = owner.Email
	}
	writeJSON(w, http.StatusCreated, map[string]any{"member": out})
}

// acceptTeamInvite resolves the owner's plan limit, then accepts
// atomically. Owner resolution needs the invite row: the store exposes
// it indirectly — a limit of 0 would always fail, so we first find the
// owner through TeamInviteOwner (store probe by token hash).
func (s *Server) acceptTeamInvite(actor store.User, token string) (store.TeamMember, error) {
	hash := auth.HashToken(token)
	ownerID, found := s.store.TeamInviteOwner(hash)
	if !found {
		return store.TeamMember{}, store.ErrInvalidTeamInvite
	}
	owner, found := s.store.UserByID(ownerID)
	if !found || owner.Suspended() {
		return store.TeamMember{}, store.ErrInvalidTeamInvite
	}
	plan := s.planFor(owner)
	return s.store.AcceptTeamInvite(hash, actor, plan.SubuserLimit, time.Now().UTC(), auth.NewID())
}

// handleDeleteTeamInvite: DELETE /api/v1/team/invites/{id}[?owner_id=]
func (s *Server) handleDeleteTeamInvite(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	owner, _, ok := s.teamManager(w, actor, r.URL.Query().Get("owner_id"))
	if !ok {
		return
	}
	if err := s.store.DeleteTeamInvite(owner.ID, r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Invite not found.")
		return
	}
	s.audit(actor.ID, "team.invite_revoked", owner.ID+" "+r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleUpdateTeamMember: PUT /api/v1/team/members/{id} {role, owner_id}
func (s *Server) handleUpdateTeamMember(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req struct {
		Role    string `json:"role"`
		OwnerID string `json:"owner_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	owner, actorRole, ok := s.teamManager(w, actor, req.OwnerID)
	if !ok {
		return
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if !store.ValidTeamRole(role) {
		writeError(w, http.StatusBadRequest, "validation_error", "role must be admin, member or viewer.")
		return
	}
	target := s.findTeamMember(owner.ID, r.PathValue("id"))
	if target == nil {
		writeError(w, http.StatusNotFound, "not_found", "Team member not found.")
		return
	}
	// Admins cannot change admins or grant admin; owner can do both.
	if actorRole != store.TeamRoleOwner && (target.Role == store.TeamRoleAdmin || role == store.TeamRoleAdmin) {
		writeError(w, http.StatusForbidden, "forbidden_role", "Only the account owner can change admin roles.")
		return
	}
	updated, err := s.store.UpdateTeamMemberRole(owner.ID, target.ID, role)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Team member not found.")
		return
	}
	s.audit(actor.ID, "team.member_role", owner.ID+" "+updated.Email+" role="+role)
	writeJSON(w, http.StatusOK, map[string]any{"member": teamMemberJSON(updated)})
}

// handleDeleteTeamMember: DELETE /api/v1/team/members/{id}[?owner_id=]
// A member may also remove themself (leave the account's team).
func (s *Server) handleDeleteTeamMember(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	ownerID := r.URL.Query().Get("owner_id")
	if ownerID == "" {
		ownerID = actor.ID
	}
	target := s.findTeamMember(ownerID, r.PathValue("id"))
	if target == nil {
		writeError(w, http.StatusNotFound, "not_found", "Team member not found.")
		return
	}
	if target.UserID != actor.ID {
		owner, actorRole, ok := s.teamManager(w, actor, ownerID)
		if !ok {
			return
		}
		_ = owner
		if actorRole != store.TeamRoleOwner && target.Role == store.TeamRoleAdmin {
			writeError(w, http.StatusForbidden, "forbidden_role", "Only the account owner can remove an admin.")
			return
		}
	}
	if err := s.store.DeleteTeamMember(ownerID, target.ID); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Team member not found.")
		return
	}
	s.audit(actor.ID, "team.member_removed", ownerID+" "+target.Email)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) findTeamMember(ownerID, memberID string) *store.TeamMember {
	for _, m := range s.store.ListTeamMembers(ownerID) {
		if m.ID == memberID {
			found := m
			return &found
		}
	}
	return nil
}
