package httpapi

// Superadmin full control: host terminal on any customer node, app
// power/delete, node delete, and user verify/role/sessions/delete.
// Every action is admin-only (requireAdmin) and audited. The admin
// terminal bypasses the owner + host-tools opt-in gates — that is the
// point of a superadmin console — but still requires a single-use WS
// ticket bound to the admin purpose, and start/stop are audited with
// an "admin" flag in the detail.

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/store"
)

// --- admin host terminal -----------------------------------------------------

// handleAdminNodeTerminalTicket: POST /api/v1/admin/nodes/{id}/terminal-ticket
func (s *Server) handleAdminNodeTerminalTicket(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	node, ok := s.store.NodeByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return
	}
	raw, err := s.storeWSTicket(admin.ID, wsPurposeAdminHostTerminal, node.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not issue ticket.")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ticket": raw, "purpose": wsPurposeAdminHostTerminal,
		"server_id": node.ID, "node_id": node.ID,
	})
}

// handleAdminHostTerminalWS: GET /api/v1/admin/nodes/{id}/host/terminal
func (s *Server) handleAdminHostTerminalWS(w http.ResponseWriter, r *http.Request) {
	s.hostTerminalWS(w, r, true)
}

// --- admin app power / delete ------------------------------------------------

func (s *Server) adminServer(w http.ResponseWriter, r *http.Request) (store.User, store.Server, bool) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return store.User{}, store.Server{}, false
	}
	srv, ok := s.store.ServerByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "App not found.")
		return store.User{}, store.Server{}, false
	}
	return admin, srv, true
}

// handleAdminAppPower: POST /api/v1/admin/apps/{id}/power {action}
func (s *Server) handleAdminAppPower(w http.ResponseWriter, r *http.Request) {
	admin, srv, ok := s.adminServer(w, r)
	if !ok {
		return
	}
	var req powerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	transitional := map[string]string{
		"start": store.ServerStatusStarting, "restart": store.ServerStatusStarting,
		"stop": store.ServerStatusStopping, "kill": store.ServerStatusStopping,
	}
	next, valid := transitional[action]
	if !valid {
		writeError(w, http.StatusBadRequest, "validation_error", "action must be start, stop, restart or kill.")
		return
	}
	if !s.hub.SendCommand(srv.NodeID, AgentCommand{Action: action, Server: s.specForAction(srv, action)}) {
		writeError(w, http.StatusServiceUnavailable, "node_offline", "VPS agent is not connected.")
		return
	}
	_ = s.store.UpdateServerState(srv.ID, next, "")
	s.audit(admin.ID, "admin.app_power."+action, srv.ID+" "+srv.Name+" owner="+srv.OwnerID)
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "status": next})
}

// handleAdminDeleteApp: DELETE /api/v1/admin/apps/{id}
func (s *Server) handleAdminDeleteApp(w http.ResponseWriter, r *http.Request) {
	admin, srv, ok := s.adminServer(w, r)
	if !ok {
		return
	}
	sent := s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "remove", Server: s.specForAction(srv, "remove")})
	for _, d := range s.store.ListDomainsByServer(srv.ID) {
		_ = s.store.DeleteDomain(srv.ID, d.Hostname)
	}
	if err := s.store.DeleteServer(srv.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not delete app.")
		return
	}
	if sent {
		s.syncProxy(srv.NodeID, "")
	}
	s.audit(admin.ID, "admin.app_delete",
		fmt.Sprintf("%s %s owner=%s agent_notified=%v", srv.ID, srv.Name, srv.OwnerID, sent))
	s.emitWebhook(srv.OwnerID, "app.deleted", map[string]any{"app_id": srv.ID, "name": srv.Name, "node_id": srv.NodeID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "agent_notified": sent})
}

// handleAdminDeleteNode: DELETE /api/v1/admin/nodes/{id}
// Refuses while apps exist on the node (delete apps first) so running
// workloads are never orphaned silently.
func (s *Server) handleAdminDeleteNode(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	node, ok := s.store.NodeByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return
	}
	if apps := s.store.ListServersByNode(node.ID); len(apps) > 0 {
		writeError(w, http.StatusConflict, "node_has_apps",
			fmt.Sprintf("This VPS still has %d app(s). Delete the apps first, then the VPS.", len(apps)))
		return
	}
	if err := s.store.DeleteNode(node.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not delete VPS.")
		return
	}
	s.audit(admin.ID, "admin.node_delete", node.ID+" "+node.Name+" owner="+node.OwnerID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- admin user controls -----------------------------------------------------

func (s *Server) adminTargetUser(w http.ResponseWriter, r *http.Request) (store.User, store.User, bool) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return store.User{}, store.User{}, false
	}
	user, ok := s.store.UserByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "User not found.")
		return store.User{}, store.User{}, false
	}
	return admin, user, true
}

// handleAdminVerifyUserEmail: POST /api/v1/admin/users/{id}/verify-email
func (s *Server) handleAdminVerifyUserEmail(w http.ResponseWriter, r *http.Request) {
	admin, user, ok := s.adminTargetUser(w, r)
	if !ok {
		return
	}
	if err := s.store.SetUserEmailVerified(user.ID, time.Now().UTC()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not verify email.")
		return
	}
	s.audit(admin.ID, "admin.user_email_verified", user.Email)
	updated, _ := s.store.UserByID(user.ID)
	writeJSON(w, http.StatusOK, map[string]any{"user": adminUserJSON(s, updated)})
}

// handleAdminSetUserRole: POST /api/v1/admin/users/{id}/role {role}
// Cannot demote yourself or the last remaining admin.
func (s *Server) handleAdminSetUserRole(w http.ResponseWriter, r *http.Request) {
	admin, user, ok := s.adminTargetUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role != store.RoleAdmin && role != store.RoleCustomer {
		writeError(w, http.StatusBadRequest, "validation_error", "role must be admin or customer.")
		return
	}
	if role == store.RoleCustomer && user.Role == store.RoleAdmin {
		if user.ID == admin.ID {
			writeError(w, http.StatusBadRequest, "validation_error", "You cannot demote yourself.")
			return
		}
		admins := 0
		for _, u := range s.store.ListUsers() {
			if u.Role == store.RoleAdmin {
				admins++
			}
		}
		if admins <= 1 {
			writeError(w, http.StatusBadRequest, "validation_error", "Cannot demote the last admin.")
			return
		}
	}
	if err := s.store.SetUserRole(user.ID, role); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not change role.")
		return
	}
	s.audit(admin.ID, "admin.user_role", user.Email+" -> "+role)
	updated, _ := s.store.UserByID(user.ID)
	writeJSON(w, http.StatusOK, map[string]any{"user": adminUserJSON(s, updated)})
}

// handleAdminRevokeUserSessions: POST /api/v1/admin/users/{id}/revoke-sessions
func (s *Server) handleAdminRevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	admin, user, ok := s.adminTargetUser(w, r)
	if !ok {
		return
	}
	if err := s.store.RevokeAllSessions(user.ID, ""); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not revoke sessions.")
		return
	}
	// Audit #77: session-revoke is the incident-response lever; API
	// keys are equally long-lived credentials and go too.
	keys, err := s.store.RevokeAllAPIKeys(user.ID, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Sessions revoked, but API keys could not be revoked.")
		return
	}
	s.audit(admin.ID, "admin.user_sessions_revoked", fmt.Sprintf("%s api_keys_revoked=%d", user.Email, keys))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAdminDeleteUser: DELETE /api/v1/admin/users/{id}
// Cannot delete yourself; refuses while the user owns VPS/apps.
func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	admin, user, ok := s.adminTargetUser(w, r)
	if !ok {
		return
	}
	if user.ID == admin.ID {
		writeError(w, http.StatusBadRequest, "validation_error", "You cannot delete your own account.")
		return
	}
	nodes := s.store.CountNodesByOwner(user.ID)
	apps := s.store.CountServersByOwner(user.ID)
	if nodes > 0 || apps > 0 {
		writeError(w, http.StatusConflict, "user_has_resources",
			fmt.Sprintf("User still owns %d VPS and %d app(s). Delete those first (VPS & Apps page), then delete the user.", nodes, apps))
		return
	}
	if err := s.store.DeleteUser(user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not delete user.")
		return
	}
	s.audit(admin.ID, "admin.user_deleted", user.Email)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
