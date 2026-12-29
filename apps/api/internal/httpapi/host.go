package httpapi

// Host tools API (audit #12): host command exec (non-PTY), firewall
// allow rules, SSH authorized_keys — per VPS, via the agent.
//
// Gates, in order: authenticated -> node visible (owner or team member,
// else 404) -> owner/admin role (member/viewer 403) -> per-node opt-in
// enabled by the owner (else 403 host_tools_disabled) -> agent online.
// Every exec/firewall/SSH-key action is audited with the actor.
// Enabling/disabling the opt-in is owner-only.

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// checkHostSuspension enforces suspension on host shell/exec paths
// (audit #77): a suspended actor is refused, and when the node owner
// is suspended their team admins are refused too — suspension must
// cut host access to the account's VPS, not only the owner's login
// actions. (The superadmin console is a separate, audited path.)
func (s *Server) checkHostSuspension(w http.ResponseWriter, actor store.User, node store.Node) bool {
	if actor.Suspended() {
		writeError(w, http.StatusForbidden, "account_suspended",
			"Your account is suspended. Host tools are disabled; contact support.")
		return false
	}
	if owner, found := s.store.UserByID(node.OwnerID); found && owner.Suspended() {
		writeError(w, http.StatusForbidden, "account_suspended",
			"The owner's account is suspended. Host tools are disabled for this VPS.")
		return false
	}
	return true
}

// hostNode resolves {id} for host tools: admin+ and opt-in enabled.
func (s *Server) hostNode(w http.ResponseWriter, r *http.Request) (store.User, store.Node, string, bool) {
	user, node, role, ok := s.accessibleNode(w, r, store.TeamRoleAdmin)
	if !ok {
		return user, node, role, false
	}
	if !s.checkHostSuspension(w, user, node) {
		return user, node, role, false
	}
	if !node.HostToolsEnabled {
		writeError(w, http.StatusForbidden, "host_tools_disabled",
			"Host tools are not enabled for this VPS. The owner can enable them on the VPS page.")
		return user, node, role, false
	}
	return user, node, role, true
}

// nodeAgentRequest runs one host action on the node's agent.
func (s *Server) nodeAgentRequest(w http.ResponseWriter, node store.Node, action string, payload any, timeout time.Duration) (json.RawMessage, bool) {
	raw, _ := json.Marshal(payload)
	msg, delivered, timedOut := s.hub.SendRequest(node.ID, AgentCommand{
		Action: action, Payload: raw,
	}, timeout)
	if !delivered {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return nil, false
	}
	if timedOut {
		writeError(w, http.StatusGatewayTimeout, "agent_timeout", "The VPS agent did not respond in time.")
		return nil, false
	}
	if msg.OK != nil && !*msg.OK {
		writeError(w, http.StatusBadGateway, "agent_error", msg.Error)
		return nil, false
	}
	return msg.Data, true
}

func writeAgentData(w http.ResponseWriter, data json.RawMessage, extra map[string]any) {
	out := map[string]any{}
	if len(data) > 0 {
		_ = json.Unmarshal(data, &out)
	}
	for k, v := range extra {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

// handleHostStatus: GET /api/v1/vps/{id}/host
func (s *Server) handleHostStatus(w http.ResponseWriter, r *http.Request) {
	_, node, role, ok := s.accessibleNode(w, r, store.TeamRoleViewer)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id": node.ID, "host_tools_enabled": node.HostToolsEnabled,
		"your_role": role, "agent_online": s.hub.AgentOnline(node.ID),
		"exec_mode": "command (non-PTY)",
	})
}

// handleHostToggle: PUT /api/v1/vps/{id}/host {enabled} — owner only.
func (s *Server) handleHostToggle(w http.ResponseWriter, r *http.Request) {
	user, node, ok := s.ownedNode(w, r) // owner-only (404 for team members)
	if !ok {
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	// Enabling host tools is a sensitive action: suspended owners
	// cannot turn it on, and a verified email is required (audit
	// #77). Disabling always stays possible.
	if req.Enabled && !s.checkHostSuspension(w, user, node) {
		return
	}
	if req.Enabled && !s.requireVerifiedEmail(w, user) {
		return
	}
	if err := s.store.SetNodeHostTools(node.ID, req.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not update host tools setting.")
		return
	}
	s.audit(user.ID, "host.tools_toggle", fmt.Sprintf("%s enabled=%v", node.ID, req.Enabled))
	writeJSON(w, http.StatusOK, map[string]any{"node_id": node.ID, "host_tools_enabled": req.Enabled})
}

// handleHostExec: POST /api/v1/vps/{id}/host/exec {command, timeout_seconds}
// Non-PTY command exec on the host, as the agent user. Audited.
func (s *Server) handleHostExec(w http.ResponseWriter, r *http.Request) {
	user, node, _, ok := s.hostNode(w, r)
	if !ok {
		return
	}
	var req struct {
		Command        string `json:"command"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	command := strings.TrimSpace(req.Command)
	if command == "" || len(command) > 4096 {
		writeError(w, http.StatusBadRequest, "validation_error", "command is required (max 4096 chars).")
		return
	}
	timeout := req.TimeoutSeconds
	if timeout <= 0 {
		timeout = 30
	}
	if timeout > 120 {
		timeout = 120
	}
	detail := command
	if len(detail) > 500 {
		detail = detail[:500] + "…"
	}
	s.audit(user.ID, "host.exec", node.ID+" $ "+detail)
	data, ok := s.nodeAgentRequest(w, node, "host_exec",
		map[string]any{"command": command, "timeout_seconds": timeout},
		time.Duration(timeout+15)*time.Second)
	if !ok {
		return
	}
	writeAgentData(w, data, map[string]any{"mode": "command (non-PTY)"})
}

// --- firewall ---------------------------------------------------------------

type firewallRuleRequest struct {
	Port   int    `json:"port"`
	Proto  string `json:"proto"`
	Source string `json:"source"`
	Action string `json:"action"` // must be "" or "allow"; deny/drop refused
}

func (req firewallRuleRequest) validate() (map[string]any, string) {
	if a := strings.ToLower(strings.TrimSpace(req.Action)); a != "" && a != "allow" {
		return nil, "Only allow rules can be managed here; deny/drop rules are refused (lockout protection)."
	}
	proto := strings.ToLower(strings.TrimSpace(req.Proto))
	if proto == "" {
		proto = "tcp"
	}
	if proto != "tcp" && proto != "udp" {
		return nil, "proto must be tcp or udp."
	}
	if req.Port < 1 || req.Port > 65535 {
		return nil, "port must be 1-65535."
	}
	source := strings.TrimSpace(req.Source)
	if source != "" && net.ParseIP(source) == nil {
		if _, _, err := net.ParseCIDR(source); err != nil {
			return nil, "source must be an IP address or CIDR."
		}
	}
	return map[string]any{"port": req.Port, "proto": proto, "source": source}, ""
}

func (s *Server) handleHostFirewallList(w http.ResponseWriter, r *http.Request) {
	_, node, _, ok := s.hostNode(w, r)
	if !ok {
		return
	}
	data, ok := s.nodeAgentRequest(w, node, "host_firewall_list", map[string]any{}, 30*time.Second)
	if !ok {
		return
	}
	writeAgentData(w, data, nil)
}

func (s *Server) handleHostFirewallAdd(w http.ResponseWriter, r *http.Request) {
	s.hostFirewallChange(w, r, "host_firewall_add", "host.firewall_allow_add")
}

func (s *Server) handleHostFirewallRemove(w http.ResponseWriter, r *http.Request) {
	s.hostFirewallChange(w, r, "host_firewall_remove", "host.firewall_allow_remove")
}

func (s *Server) hostFirewallChange(w http.ResponseWriter, r *http.Request, action, auditAction string) {
	user, node, _, ok := s.hostNode(w, r)
	if !ok {
		return
	}
	var req firewallRuleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	payload, errMsg := req.validate()
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	s.audit(user.ID, auditAction, fmt.Sprintf("%s allow %s/%s from %s",
		node.ID, payload["proto"], strconv.Itoa(req.Port), req.Source))
	data, ok := s.nodeAgentRequest(w, node, action, payload, 30*time.Second)
	if !ok {
		return
	}
	writeAgentData(w, data, nil)
}

// --- SSH keys ---------------------------------------------------------------

func (s *Server) handleHostSSHKeysList(w http.ResponseWriter, r *http.Request) {
	_, node, _, ok := s.hostNode(w, r)
	if !ok {
		return
	}
	data, ok := s.nodeAgentRequest(w, node, "host_ssh_keys_list", map[string]any{}, 30*time.Second)
	if !ok {
		return
	}
	writeAgentData(w, data, nil)
}

func (s *Server) handleHostSSHKeyAdd(w http.ResponseWriter, r *http.Request) {
	user, node, _, ok := s.hostNode(w, r)
	if !ok {
		return
	}
	var req struct {
		PublicKey string `json:"public_key"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	key := strings.TrimSpace(req.PublicKey)
	if key == "" || strings.Contains(key, "PRIVATE KEY") {
		writeError(w, http.StatusBadRequest, "validation_error",
			"Paste one public key line (never a private key).")
		return
	}
	// Audit the comment/type only, never the full key body.
	fields := strings.Fields(key)
	summary := ""
	if len(fields) > 0 {
		summary = fields[0]
	}
	if len(fields) > 2 {
		summary += " " + strings.Join(fields[2:], " ")
	}
	s.audit(user.ID, "host.ssh_key_add", node.ID+" "+summary)
	data, ok := s.nodeAgentRequest(w, node, "host_ssh_key_add",
		map[string]any{"public_key": key}, 30*time.Second)
	if !ok {
		return
	}
	writeAgentData(w, data, nil)
}

func (s *Server) handleHostSSHKeyRemove(w http.ResponseWriter, r *http.Request) {
	user, node, _, ok := s.hostNode(w, r)
	if !ok {
		return
	}
	var req struct {
		Fingerprint string `json:"fingerprint"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Fingerprint) == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "fingerprint is required.")
		return
	}
	s.audit(user.ID, "host.ssh_key_remove", node.ID+" "+req.Fingerprint)
	data, ok := s.nodeAgentRequest(w, node, "host_ssh_key_remove",
		map[string]any{"fingerprint": req.Fingerprint}, 30*time.Second)
	if !ok {
		return
	}
	writeAgentData(w, data, nil)
}

// handleHostTerminalWS: GET /api/v1/vps/{id}/host/terminal
// Browser WS <-> agent host PTY session (full VPS shell, root when the
// agent runs as root). Gates re-checked here even though ticket
// issuance enforces them: owner/admin, host-tools opt-in, agent online.
// Output routes back through hub.termSubs by session ID, same as the
// container terminal. 30-minute session cap, audited start/stop.
func (s *Server) handleHostTerminalWS(w http.ResponseWriter, r *http.Request) {
	s.hostTerminalWS(w, r, false)
}

// hostTerminalWS serves the VPS PTY socket. admin=true is the
// superadmin console: platform-admin role required, owner/host-tools
// gates bypassed, audit detail flagged "admin".
func (s *Server) hostTerminalWS(w http.ResponseWriter, r *http.Request, admin bool) {
	purpose := wsPurposeHostTerminal
	if admin {
		purpose = wsPurposeAdminHostTerminal
	}
	user, ok := s.authenticateBrowserWS(w, r, purpose, r.PathValue("id"))
	if !ok {
		return
	}
	if admin && user.Role != store.RoleAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "Admin access required.")
		return
	}
	node, ok := s.store.NodeByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return
	}
	if !admin {
		role, related := s.teamRole(user, node.OwnerID)
		if !related {
			writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
			return
		}
		if !requireRole(w, role, store.TeamRoleAdmin) {
			return
		}
		// Owner suspension blocks team admins too (audit #77); the
		// actor's own suspension is already rejected in
		// authenticateBrowserWS.
		if !s.checkHostSuspension(w, user, node) {
			return
		}
		if !node.HostToolsEnabled {
			writeError(w, http.StatusForbidden, "host_tools_disabled",
				"Host tools are not enabled for this VPS. The owner can enable them on the VPS page.")
			return
		}
	}
	if !s.hub.AgentOnline(node.ID) {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return
	}
	upgrader := s.browserWSUpgrader()
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	sessionID := auth.NewID()
	sub := &consoleSub{ws: ws, nodeID: node.ID}
	s.hub.mu.Lock()
	s.hub.termSubs[sessionID] = sub
	s.hub.mu.Unlock()
	defer func() {
		s.hub.mu.Lock()
		delete(s.hub.termSubs, sessionID)
		s.hub.mu.Unlock()
		raw, _ := json.Marshal(map[string]any{"session_id": sessionID})
		s.hub.SendCommand(node.ID, AgentCommand{Action: "host_terminal_close", Payload: raw})
		sub.close()
		_ = ws.Close()
		s.audit(user.ID, "host.console.stop", node.ID+adminFlag(admin))
	}()

	raw, _ := json.Marshal(map[string]any{"session_id": sessionID, "cols": 120, "rows": 32})
	msg, delivered, timedOut := s.hub.SendRequest(node.ID, AgentCommand{
		Action: "host_terminal_start", Payload: raw,
	}, 30*time.Second)
	if !delivered || timedOut || (msg.OK != nil && !*msg.OK) {
		sub.send(AgentMessage{Type: "event", Event: "terminal_closed", SessionID: sessionID,
			Error: "could not start VPS console: " + msg.Error})
		return
	}
	s.audit(user.ID, "host.console.start", node.ID+adminFlag(admin))
	sub.send(AgentMessage{Type: "event", Event: "terminal_ready", SessionID: sessionID})

	ws.SetReadLimit(1 << 20)
	_ = ws.SetReadDeadline(time.Now().Add(30 * time.Minute)) // session timeout
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var parsed struct {
			Type string `json:"type"`
			Data string `json:"data"` // base64 keystrokes
			Cols int    `json:"cols"`
			Rows int    `json:"rows"`
		}
		if json.Unmarshal(data, &parsed) != nil {
			continue
		}
		switch parsed.Type {
		case "input":
			payload, _ := json.Marshal(map[string]any{"session_id": sessionID, "data": parsed.Data})
			s.hub.SendCommand(node.ID, AgentCommand{Action: "host_terminal_input", Payload: payload})
		case "resize":
			payload, _ := json.Marshal(map[string]any{"session_id": sessionID, "cols": parsed.Cols, "rows": parsed.Rows})
			s.hub.SendCommand(node.ID, AgentCommand{Action: "host_terminal_resize", Payload: payload})
		case "close":
			return
		}
	}
}

func adminFlag(admin bool) string {
	if admin {
		return " admin"
	}
	return ""
}
