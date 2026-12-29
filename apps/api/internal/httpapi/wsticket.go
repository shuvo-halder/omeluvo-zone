package httpapi

// Browser WebSocket tickets (audit #5).
//
// Browsers cannot set Authorization headers on a WebSocket, and putting
// the long-lived session token in the socket URL (?token=...) leaks it
// into proxy/access logs and browser history. Instead the web client
// first calls POST /api/v1/ws-ticket with its normal Bearer session and
// receives a short-lived (60s), single-purpose, single-use ticket bound
// to (user, purpose, server). Only that ticket travels in the socket
// URL (?ticket=...); a session token in the URL is rejected outright.
//
// Tickets live in process memory: they are consumed by the same API
// instance that issued them. With multiple API replicas behind a load
// balancer a ticket could land on a different instance and be rejected
// (the client then fetches a fresh ticket and retries) — move this to
// Redis/Postgres before running more than one API instance. The agent
// socket is unaffected: agents are non-browser clients and keep using
// their Bearer agent token, origin-agnostic.

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// wsTicketTTL bounds how long an issued ticket stays usable. Keep it
// short: the client fetches it immediately before dialing.
const wsTicketTTL = 60 * time.Second

// Browser socket purposes a ticket can be bound to.
const (
	wsPurposeConsole      = "console"
	wsPurposeTerminal     = "terminal"
	wsPurposeHostTerminal = "host-terminal" // server_id field carries the node ID
	// Superadmin console on any node (admin route only; a customer
	// host-terminal ticket can never open the admin socket).
	wsPurposeAdminHostTerminal = "admin-host-terminal"
)

type wsTicket struct {
	userID    string
	purpose   string
	serverID  string
	expiresAt time.Time
}

// handleWSTicket issues a single-use browser WebSocket ticket.
// Body: {"purpose":"console"|"terminal"|"host-terminal","server_id":"..."}.
// For host-terminal, server_id is the VPS node ID and the gates are the
// host-tools ones: owner/admin + per-node opt-in enabled.
func (s *Server) handleWSTicket(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req struct {
		Purpose  string `json:"purpose"`
		ServerID string `json:"server_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Purpose != wsPurposeConsole && req.Purpose != wsPurposeTerminal &&
		req.Purpose != wsPurposeHostTerminal {
		writeError(w, http.StatusBadRequest, "validation_error",
			"purpose must be \"console\", \"terminal\" or \"host-terminal\".")
		return
	}
	if req.Purpose == wsPurposeHostTerminal {
		s.issueHostTerminalTicket(w, user, strings.TrimSpace(req.ServerID))
		return
	}
	srv, ok := s.store.ServerByID(strings.TrimSpace(req.ServerID))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Server not found.")
		return
	}
	// Console (logs) is viewer+; terminal needs member+ (audit #11).
	role, related := s.teamRole(user, srv.OwnerID)
	if !related {
		writeError(w, http.StatusNotFound, "not_found", "Server not found.")
		return
	}
	minRole := store.TeamRoleViewer
	if req.Purpose == wsPurposeTerminal {
		minRole = store.TeamRoleMember
	}
	if !requireRole(w, role, minRole) {
		return
	}
	raw, err := auth.GenerateToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not issue ticket.")
		return
	}
	now := time.Now().UTC()
	s.wsTicketsMu.Lock()
	if s.wsTickets == nil {
		s.wsTickets = map[string]wsTicket{}
	}
	// Opportunistic cleanup so abandoned tickets cannot grow the map.
	for hash, t := range s.wsTickets {
		if !now.Before(t.expiresAt) {
			delete(s.wsTickets, hash)
		}
	}
	s.wsTickets[auth.HashToken(raw)] = wsTicket{
		userID:    user.ID,
		purpose:   req.Purpose,
		serverID:  srv.ID,
		expiresAt: now.Add(wsTicketTTL),
	}
	s.wsTicketsMu.Unlock()
	writeJSON(w, http.StatusCreated, map[string]any{
		"ticket":             raw,
		"purpose":            req.Purpose,
		"server_id":          srv.ID,
		"expires_in_seconds": int(wsTicketTTL.Seconds()),
		"expires_at":         now.Add(wsTicketTTL).Format(time.RFC3339),
	})
}

// consumeWSTicket atomically removes and validates a ticket. A ticket
// presented for the wrong purpose/server, or after expiry, is burned
// either way so it cannot be probed or replayed.
func (s *Server) consumeWSTicket(raw, purpose, serverID string, now time.Time) (wsTicket, bool) {
	if raw == "" {
		return wsTicket{}, false
	}
	hash := auth.HashToken(raw)
	s.wsTicketsMu.Lock()
	t, ok := s.wsTickets[hash]
	if ok {
		delete(s.wsTickets, hash)
	}
	s.wsTicketsMu.Unlock()
	if !ok || t.purpose != purpose || t.serverID != serverID || !now.Before(t.expiresAt) {
		return wsTicket{}, false
	}
	return t, true
}

// allowedBrowserOrigins is the Origin allowlist for browser sockets and
// CORS: WEB_ORIGIN (comma-separated) plus the panel's public origin
// (PANEL_PUBLIC_URL), so the production same-origin deployment works
// even when WEB_ORIGIN was never set explicitly.
func (s *Server) allowedBrowserOrigins() []string {
	return s.cfg.AllowedOrigins()
}

// checkBrowserOrigin reports whether a browser socket's Origin may
// connect. Browsers always send Origin on WebSocket handshakes, so a
// present-but-unlisted Origin is a cross-site attempt and is rejected.
// An absent Origin means a non-browser client; the single-use ticket is
// still required, so that case is allowed. When no origin is configured
// at all (dev only — Load defaults WEB_ORIGIN), same-host origins are
// allowed as a fallback; New() logs that this fallback is active.
func (s *Server) checkBrowserOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	normalized, ok := normalizeOrigin(origin)
	if !ok {
		return false
	}
	allowed := s.allowedBrowserOrigins()
	for _, a := range allowed {
		if normalized == a {
			return true
		}
	}
	if len(allowed) == 0 {
		// Dev fallback: same host as the API request itself.
		if u, err := url.Parse(normalized); err == nil && u.Host == r.Host {
			return true
		}
	}
	return false
}

// normalizeOrigin reduces an Origin header / configured URL to
// "scheme://host" (lowercase), rejecting anything with a path, query,
// fragment or userinfo.
func normalizeOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil ||
		(u.Scheme != "http" && u.Scheme != "https") ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), true
}

// browserWSUpgrader is for browser console/terminal sockets: Origin is
// enforced against the allowlist (defence in depth — the handler checks
// it before consuming the ticket, so a rejected origin does not burn
// the ticket).
func (s *Server) browserWSUpgrader() websocket.Upgrader {
	return websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     s.checkBrowserOrigin,
	}
}

// authenticateBrowserWS authorizes a browser console/terminal socket:
// Origin allowlist + single-use ticket bound to purpose+server. Session
// tokens in the URL (?token=) are rejected explicitly, and neither the
// Bearer header nor the session cookie substitutes for a ticket.
func (s *Server) authenticateBrowserWS(w http.ResponseWriter, r *http.Request, purpose, serverID string) (store.User, bool) {
	if r.URL.Query().Get("token") != "" {
		writeError(w, http.StatusUnauthorized, "unauthorized",
			"Session tokens must not be sent in the WebSocket URL; fetch a ticket from POST /api/v1/ws-ticket.")
		return store.User{}, false
	}
	if !s.checkBrowserOrigin(r) {
		writeError(w, http.StatusForbidden, "origin_not_allowed",
			"This origin is not allowed to open a panel WebSocket.")
		return store.User{}, false
	}
	ticket, ok := s.consumeWSTicket(r.URL.Query().Get("ticket"), purpose, serverID, time.Now().UTC())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized",
			"WebSocket ticket is invalid, expired, or already used.")
		return store.User{}, false
	}
	user, ok := s.store.UserByID(ticket.userID)
	if !ok || user.Suspended() {
		writeError(w, http.StatusUnauthorized, "unauthorized", "WebSocket ticket is invalid.")
		return store.User{}, false
	}
	return user, true
}

// storeWSTicket creates + stores a single-use ticket, returning raw.
func (s *Server) storeWSTicket(userID, purpose, serverID string) (string, error) {
	raw, err := auth.GenerateToken()
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	s.wsTicketsMu.Lock()
	if s.wsTickets == nil {
		s.wsTickets = map[string]wsTicket{}
	}
	for hash, t := range s.wsTickets {
		if !now.Before(t.expiresAt) {
			delete(s.wsTickets, hash)
		}
	}
	s.wsTickets[auth.HashToken(raw)] = wsTicket{
		userID: userID, purpose: purpose, serverID: serverID,
		expiresAt: now.Add(wsTicketTTL),
	}
	s.wsTicketsMu.Unlock()
	return raw, nil
}

// issueHostTerminalTicket binds a ticket to (user, host-terminal, node)
// after the host-tools gates: node visible (else 404), owner/admin,
// opt-in enabled (else 403 host_tools_disabled).
func (s *Server) issueHostTerminalTicket(w http.ResponseWriter, user store.User, nodeID string) {
	node, ok := s.store.NodeByID(nodeID)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return
	}
	role, related := s.teamRole(user, node.OwnerID)
	if !related {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return
	}
	if !requireRole(w, role, store.TeamRoleAdmin) {
		return
	}
	// Audit #77: suspended actor, or suspended owner (team admin),
	// gets no host-terminal ticket.
	if !s.checkHostSuspension(w, user, node) {
		return
	}
	if !node.HostToolsEnabled {
		writeError(w, http.StatusForbidden, "host_tools_disabled",
			"Host tools are not enabled for this VPS. The owner can enable them on the VPS page.")
		return
	}
	raw, err := auth.GenerateToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not issue ticket.")
		return
	}
	now := time.Now().UTC()
	s.wsTicketsMu.Lock()
	if s.wsTickets == nil {
		s.wsTickets = map[string]wsTicket{}
	}
	for hash, t := range s.wsTickets {
		if !now.Before(t.expiresAt) {
			delete(s.wsTickets, hash)
		}
	}
	s.wsTickets[auth.HashToken(raw)] = wsTicket{
		userID:    user.ID,
		purpose:   wsPurposeHostTerminal,
		serverID:  node.ID,
		expiresAt: now.Add(wsTicketTTL),
	}
	s.wsTicketsMu.Unlock()
	writeJSON(w, http.StatusCreated, map[string]any{
		"ticket":             raw,
		"purpose":            wsPurposeHostTerminal,
		"server_id":          node.ID,
		"node_id":            node.ID,
		"expires_in_seconds": int(wsTicketTTL.Seconds()),
		"expires_at":         now.Add(wsTicketTTL).Format(time.RFC3339),
	})
}
