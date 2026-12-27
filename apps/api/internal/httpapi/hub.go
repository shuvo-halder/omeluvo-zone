package httpapi

// Agent channel (Phase 1): agents dial OUT to GET /api/v1/agent/ws
// (wss:// in production) authenticated with their agent credential
// (Bearer header; only its SHA-256 hash is stored). The API sends
// commands, the agent streams events back:
//
//	API -> agent  {"type":"command","command_id":"...","action":"create|
//	               start|stop|restart|kill|remove|console_input|stats",
//	               "server":{spec},"input":"..."}
//	agent -> API  {"type":"hello"|"heartbeat","agent_version":"...","capacity":{...}}
//	agent -> API  {"type":"event","event":"status|console|stats|command_result",
//	               "server_id":"...","status":"...","container_id":"...",
//	               "line":"...","stats":{...},"command_id":"...","ok":true}
//
// Browser console clients subscribe per-server and receive the same
// status/console/stats events. Optional mTLS: when API_CLIENT_CA is set
// the API requests+verifies a client certificate if presented (cert
// issuance/rotation is Phase 4 hardening; see docs/PHASE1.md).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// ServiceSpec is one resolved container in an app stack.
type ServiceSpec struct {
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Env           map[string]string `json:"env,omitempty"`
	Command       []string          `json:"command,omitempty"`
	Volumes       []store.VolumeDef `json:"volumes,omitempty"`
	ContainerPort int               `json:"container_port,omitempty"`
	Main          bool              `json:"main,omitempty"`
	DependsOn     []string          `json:"depends_on,omitempty"`
}

// ProxyRoute is one domain -> app upstream mapping for the Caddy proxy.
type ProxyRoute struct {
	Domain   string `json:"domain"`
	Upstream string `json:"upstream"` // container alias:port on the proxy network
	ServerID string `json:"server_id"`
}

// ServerSpec is the app stack spec sent to the agent. Image/Env/Port mirror
// the main service for older agents; Services carries the full stack.
type ServerSpec struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Env           map[string]string `json:"env"`
	MemoryMB      int               `json:"memory_mb"`
	CPULimit      int               `json:"cpu_limit"`
	Port          int               `json:"port"` // host port, 0 = private
	ContainerPort int               `json:"container_port,omitempty"`
	Protocol      string            `json:"protocol"`
	ContainerID   string            `json:"container_id,omitempty"`
	Services      []ServiceSpec     `json:"services,omitempty"`
	Domains       []string          `json:"domains,omitempty"`
}

// AgentCommand is an API -> agent message.
type AgentCommand struct {
	Type      string          `json:"type"`
	CommandID string          `json:"command_id"`
	Action    string          `json:"action"`
	Server    ServerSpec      `json:"server"`
	Input     string          `json:"input,omitempty"`
	Routes    []ProxyRoute    `json:"routes,omitempty"`  // proxy_sync only
	Payload   json.RawMessage `json:"payload,omitempty"` // Phase 3 action params
}

// ServerStats is a point-in-time container resource snapshot.
type ServerStats struct {
	CPUPercent float64 `json:"cpu_percent"`
	MemoryMB   float64 `json:"memory_mb"`
	MemoryPct  float64 `json:"memory_percent"`
	NetRxMB    float64 `json:"net_rx_mb"`
	NetTxMB    float64 `json:"net_tx_mb"`
	At         string  `json:"at,omitempty"`
}

// AgentMessage is an agent -> API message.
type AgentMessage struct {
	Type         string          `json:"type"`
	Event        string          `json:"event,omitempty"`
	AgentVersion string          `json:"agent_version,omitempty"`
	OS           string          `json:"os,omitempty"`
	Arch         string          `json:"arch,omitempty"`
	Hostname     string          `json:"hostname,omitempty"`
	Capacity     store.Capacity  `json:"capacity,omitempty"`
	ServerID     string          `json:"server_id,omitempty"`
	Status       string          `json:"status,omitempty"`
	ContainerID  string          `json:"container_id,omitempty"`
	Line         string          `json:"line,omitempty"`
	Stats        *ServerStats    `json:"stats,omitempty"`
	CommandID    string          `json:"command_id,omitempty"`
	OK           *bool           `json:"ok,omitempty"`
	Error        string          `json:"error,omitempty"`
	Domain       string          `json:"domain,omitempty"`
	ProxyStatus  string          `json:"proxy_status,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
	DataB64      string          `json:"data_b64,omitempty"`
	Seq          int64           `json:"seq,omitempty"` // backup download chunk sequence
	SessionID    string          `json:"session_id,omitempty"`
	Metrics      *HostMetrics    `json:"metrics,omitempty"`
	AppMetrics   []AppMetric     `json:"app_metrics,omitempty"`
}

// HostMetrics mirrors the agent sysinfo sample.
type HostMetrics struct {
	CPUPercent    float64 `json:"cpu_percent"`
	MemoryPercent float64 `json:"memory_percent"`
	MemoryUsedMB  float64 `json:"memory_used_mb"`
	DiskPercent   float64 `json:"disk_percent"`
}

// AppMetric is one app stats sample from a heartbeat.
type AppMetric struct {
	ServerID string      `json:"server_id"`
	Stats    ServerStats `json:"stats"`
}

type agentConn struct {
	nodeID string
	ws     *websocket.Conn
	mu     sync.Mutex
}

func (c *agentConn) send(v any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.ws.WriteJSON(v)
}

type consoleSub struct {
	ws *websocket.Conn
	mu sync.Mutex
	// nodeID owns this terminal session (#63): agent terminal_data is
	// only routed when it comes from that node.
	nodeID string
}

func (c *consoleSub) send(v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = c.ws.WriteJSON(v)
}

// Hub tracks connected agents, console subscribers and last-known stats.
type Hub struct {
	mu       sync.RWMutex
	agents   map[string]*agentConn // nodeID -> conn
	subs     map[string]map[*consoleSub]bool
	stats    map[string]ServerStats
	pending  map[string]*pendingRequest // commandID -> waiter (Phase 3)
	streams  map[string]*agentStream    // commandID -> chunk stream (audit #10)
	termSubs map[string]*consoleSub     // terminal sessionID -> browser
}

func NewHub() *Hub {
	return &Hub{
		agents:   map[string]*agentConn{},
		subs:     map[string]map[*consoleSub]bool{},
		stats:    map[string]ServerStats{},
		pending:  map[string]*pendingRequest{},
		streams:  map[string]*agentStream{},
		termSubs: map[string]*consoleSub{},
	}
}

// AgentOnline reports whether an agent WS is currently connected.
func (h *Hub) AgentOnline(nodeID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.agents[nodeID]
	return ok
}

// OnlineCount reports how many agents are currently connected.
func (h *Hub) OnlineCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.agents)
}

// DisconnectAgent drops a node's live agent connection (token
// rotation/revocation, audit #8). True when a connection was dropped.
// The agent's reconnect attempt then fails auth with the old token.
func (h *Hub) DisconnectAgent(nodeID string) bool {
	h.mu.Lock()
	conn, ok := h.agents[nodeID]
	if ok {
		delete(h.agents, nodeID)
	}
	h.mu.Unlock()
	if ok {
		_ = conn.ws.Close()
	}
	return ok
}

// SendCommand dispatches a command to a node's agent. False = not connected.
func (h *Hub) SendCommand(nodeID string, cmd AgentCommand) bool {
	h.mu.RLock()
	conn, ok := h.agents[nodeID]
	h.mu.RUnlock()
	if !ok {
		return false
	}
	cmd.Type = "command"
	if cmd.CommandID == "" {
		cmd.CommandID = auth.NewID()
	}
	return conn.send(cmd) == nil
}

// pendingRequest is a SendRequest waiter bound to its node (#63).
type pendingRequest struct {
	nodeID string
	ch     chan AgentMessage
}

// SendRequest sends a command and waits for its command_result.
// Returns (result, delivered, timedOut).
func (h *Hub) SendRequest(nodeID string, cmd AgentCommand, timeout time.Duration) (AgentMessage, bool, bool) {
	if cmd.CommandID == "" {
		cmd.CommandID = auth.NewID()
	}
	ch := make(chan AgentMessage, 1)
	h.mu.Lock()
	h.pending[cmd.CommandID] = &pendingRequest{nodeID: nodeID, ch: ch}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, cmd.CommandID)
		h.mu.Unlock()
	}()
	if !h.SendCommand(nodeID, cmd) {
		return AgentMessage{}, false, false
	}
	select {
	case msg := <-ch:
		return msg, true, false
	case <-time.After(timeout):
		return AgentMessage{}, true, true
	}
}

// agentStream is a chunked agent->panel stream (backup download,
// audit #10). The HTTP handler consumes ch; closing done (client
// disconnect / handler exit) unblocks a producer waiting on a full
// buffer so the agent read loop never wedges.
type agentStream struct {
	ch     chan AgentMessage
	done   chan struct{}
	nodeID string // owning node (#63)
}

// OpenStream registers a chunk stream for commandID. Call before
// sending the command; CloseStream when done consuming.
func (h *Hub) OpenStream(commandID, nodeID string) *agentStream {
	s := &agentStream{ch: make(chan AgentMessage, 16), done: make(chan struct{}), nodeID: nodeID}
	h.mu.Lock()
	h.streams[commandID] = s
	h.mu.Unlock()
	return s
}

func (h *Hub) CloseStream(commandID string) {
	h.mu.Lock()
	s, ok := h.streams[commandID]
	if ok {
		delete(h.streams, commandID)
	}
	h.mu.Unlock()
	if ok {
		close(s.done)
	}
}

func (h *Hub) streamFor(commandID string) *agentStream {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.streams[commandID]
}

// LastStats returns the most recent stats snapshot for a server.
func (h *Hub) LastStats(serverID string) (ServerStats, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	st, ok := h.stats[serverID]
	return st, ok
}

func (h *Hub) broadcast(serverID string, msg AgentMessage) {
	h.mu.RLock()
	subs := make([]*consoleSub, 0, len(h.subs[serverID]))
	for sub := range h.subs[serverID] {
		subs = append(subs, sub)
	}
	h.mu.RUnlock()
	for _, sub := range subs {
		sub.send(msg)
	}
}

// agentWSReadLimit bounds one agent->panel WebSocket message
// (audit #69). See handleAgentWS for the chunked large-payload paths.
const agentWSReadLimit = 8 << 20

// agentWSUpgrader is for the agent channel only: agents are
// non-browser clients authenticated by their Bearer agent token, so
// Origin is not applicable. Browser sockets use browserWSUpgrader
// (Origin allowlist + single-use ticket, see wsticket.go).
var agentWSUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// handleAgentWS upgrades an authenticated agent connection.
func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	// Bearer token + certificate-to-node binding when a certificate is
	// presented, directly (API-terminated TLS) or forwarded by a
	// trusted proxy (Caddy). No certificate = token-only mode, logged
	// below so it is never silent. See agentauth.go.
	node, authMode, ok := s.authenticateAgent(w, r)
	if !ok {
		return
	}
	ws, err := agentWSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn := &agentConn{nodeID: node.ID, ws: ws}
	s.hub.mu.Lock()
	if old, exists := s.hub.agents[node.ID]; exists {
		_ = old.ws.Close() // newest connection wins
	}
	s.hub.agents[node.ID] = conn
	s.hub.mu.Unlock()
	if node.Status != store.NodeStatusOnline {
		s.emitWebhook(node.OwnerID, "node.online", map[string]any{"node_id": node.ID, "name": node.Name})
	}
	_ = s.store.UpdateNodeHeartbeat(node.ID, node.AgentVersion, node.Capacity, time.Now().UTC())
	_ = s.store.UpdateNodePublicIP(node.ID, s.clientIP(r))
	s.logger.Printf("agent connected node=%s name=%s auth=%s", node.ID, node.Name, authMode)
	// Re-assert reverse-proxy routes so domains survive agent/VPS restarts.
	go s.syncProxy(node.ID, "")
	defer func() {
		s.hub.mu.Lock()
		wasCurrent := s.hub.agents[node.ID] == conn
		if wasCurrent {
			delete(s.hub.agents, node.ID)
		}
		s.hub.mu.Unlock()
		if wasCurrent {
			_ = s.store.SetNodeStatus(node.ID, store.NodeStatusOffline)
			s.emitWebhook(node.OwnerID, "node.offline", map[string]any{"node_id": node.ID, "name": node.Name})
		}
		_ = ws.Close()
		s.logger.Printf("agent disconnected node=%s", node.ID)
	}()

	// 8 MiB read limit (audit #69). Large payloads are chunked well
	// below this: backup download 512 KiB chunks, file download
	// 768 KiB chunks, terminal/console/exec outputs are capped far
	// smaller. A single oversized message drops the connection.
	ws.SetReadLimit(agentWSReadLimit)
	_ = ws.SetReadDeadline(time.Now().Add(60 * time.Second))
	ws.SetPongHandler(func(string) error {
		return ws.SetReadDeadline(time.Now().Add(60 * time.Second))
	})
	go func() { // ping keepalive
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			conn.mu.Lock()
			err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
			conn.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()

	for {
		var msg AgentMessage
		if err := ws.ReadJSON(&msg); err != nil {
			return
		}
		_ = ws.SetReadDeadline(time.Now().Add(60 * time.Second))
		s.handleAgentMessage(node, msg)
	}
}

func (s *Server) handleAgentMessage(node store.Node, msg AgentMessage) {
	now := time.Now().UTC()
	switch msg.Type {
	case "hello", "heartbeat":
		_ = s.store.UpdateNodeHeartbeat(node.ID, strings.TrimSpace(msg.AgentVersion), msg.Capacity, now)
		if msg.OS != "" || msg.Arch != "" || msg.Hostname != "" {
			_ = s.store.UpdateNodeOS(node.ID, strings.TrimSpace(msg.Hostname),
				strings.TrimSpace(msg.OS), strings.TrimSpace(msg.Arch))
		}
		s.ingestMetrics(node, msg, now)
	case "event":
		if msg.Event == "agent_update_status" {
			s.logger.Printf("agent update node=%s status=%s error=%q", node.ID, msg.Status, msg.Error)
			s.audit(node.OwnerID, "agent.update_status",
				fmt.Sprintf("node=%s status=%s %s", node.ID, msg.Status, msg.Error))
			return
		}
		if msg.Event == "terminal_data" || msg.Event == "terminal_closed" {
			s.hub.mu.RLock()
			sub := s.hub.termSubs[msg.SessionID]
			s.hub.mu.RUnlock()
			if sub != nil && sub.nodeID != "" && sub.nodeID != node.ID {
				s.logger.Printf("agent terminal_data for foreign session node=%s session=%s", node.ID, msg.SessionID)
				return
			}
			if sub != nil {
				sub.send(msg)
			}
			return
		}
		// Chunked backup download (audit #10): start/chunk events and
		// the final command_result go to the registered stream.
		if msg.CommandID != "" && (msg.Event == "backup_download_start" ||
			msg.Event == "backup_chunk" || msg.Event == "command_result") {
			if stream := s.hub.streamFor(msg.CommandID); stream != nil && stream.nodeID == node.ID {
				select {
				case stream.ch <- msg:
				case <-stream.done:
				}
				return
			}
		}
		if msg.Event == "command_result" && msg.CommandID != "" {
			s.hub.mu.RLock()
			pend := s.hub.pending[msg.CommandID]
			s.hub.mu.RUnlock()
			if pend != nil && pend.nodeID != node.ID {
				s.logger.Printf("agent command_result for foreign command node=%s command=%s", node.ID, msg.CommandID)
				return
			}
			if pend != nil {
				select {
				case pend.ch <- msg:
				default:
				}
				if msg.Status == "" {
					return // Phase 3 request/response: no status side effects
				}
			}
		}
		if msg.Event == "proxy_result" && msg.Domain != "" && msg.ProxyStatus != "" {
			_ = s.store.SetDomainStatus(node.ID, msg.Domain, msg.ProxyStatus)
		}
		if msg.ServerID == "" {
			return
		}
		// Only accept events for servers that belong to this node.
		srv, ok := s.store.ServerByID(msg.ServerID)
		if !ok || srv.NodeID != node.ID {
			s.logger.Printf("agent event for foreign/unknown server node=%s server=%s", node.ID, msg.ServerID)
			return
		}
		switch msg.Event {
		case "status", "command_result":
			if (msg.Status == store.ServerStatusOffline || msg.Status == store.ServerStatusError) &&
				srv.Status == store.ServerStatusOnline {
				go s.fireAlert(srv.OwnerID, node.ID, srv.ID, "app_down",
					"App "+srv.Name+" went "+msg.Status+".", false)
				s.emitWebhook(srv.OwnerID, "app.offline", map[string]any{"app_id": srv.ID, "name": srv.Name, "node_id": node.ID, "status": msg.Status})
			}
			if msg.Status == store.ServerStatusOnline && srv.Status != store.ServerStatusOnline {
				s.emitWebhook(srv.OwnerID, "app.online", map[string]any{"app_id": srv.ID, "name": srv.Name, "node_id": node.ID})
			}
			if msg.Status != "" {
				_ = s.store.UpdateServerState(msg.ServerID, msg.Status, msg.ContainerID)
				// Degraded/error carry a human reason; online clears it (#13).
				reason := ""
				if msg.Status == store.ServerStatusDegraded || msg.Status == store.ServerStatusError {
					reason = msg.Error
				}
				_ = s.store.SetServerStatus(msg.ServerID, msg.Status, reason)
			} else if msg.ContainerID != "" {
				_ = s.store.UpdateServerState(msg.ServerID, "", msg.ContainerID)
			}
			if msg.OK != nil && !*msg.OK && msg.Error != "" {
				s.logger.Printf("agent command failed server=%s: %s", msg.ServerID, msg.Error)
				if msg.Status == "" {
					_ = s.store.UpdateServerState(msg.ServerID, store.ServerStatusError, msg.ContainerID)
					msg.Status = store.ServerStatusError
				}
			}
		case "stats":
			if msg.Stats != nil {
				msg.Stats.At = now.Format(time.RFC3339)
				s.hub.mu.Lock()
				s.hub.stats[msg.ServerID] = *msg.Stats
				s.hub.mu.Unlock()
			}
		}
		s.hub.broadcast(msg.ServerID, msg)
	}
}

// handleServerConsoleWS streams console/status/stats to the browser and
// forwards command input to the agent. Auth: single-use ?ticket= from
// POST /api/v1/ws-ticket (purpose "console") + Origin allowlist; session
// tokens in the URL are rejected (audit #5, see wsticket.go).
func (s *Server) handleServerConsoleWS(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticateBrowserWS(w, r, wsPurposeConsole, r.PathValue("id"))
	if !ok {
		return
	}
	srv, ok := s.store.ServerByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Server not found.")
		return
	}
	// Console log stream is viewer+; console INPUT needs member+
	// (audit #11), enforced in the read loop below.
	role, related := s.teamRole(user, srv.OwnerID)
	if !related {
		writeError(w, http.StatusNotFound, "not_found", "Server not found.")
		return
	}
	upgrader := s.browserWSUpgrader()
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	sub := &consoleSub{ws: ws}
	s.hub.mu.Lock()
	if s.hub.subs[srv.ID] == nil {
		s.hub.subs[srv.ID] = map[*consoleSub]bool{}
	}
	s.hub.subs[srv.ID][sub] = true
	s.hub.mu.Unlock()
	defer func() {
		s.hub.mu.Lock()
		delete(s.hub.subs[srv.ID], sub)
		s.hub.mu.Unlock()
		_ = ws.Close()
	}()

	sub.send(AgentMessage{Type: "event", Event: "status", ServerID: srv.ID, Status: srv.Status, ContainerID: srv.ContainerID})
	// Ask the agent to (re)attach log streaming for this server.
	s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "console_attach", Server: s.specFor(srv)})

	ws.SetReadLimit(64 << 10)
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		input := strings.TrimSpace(string(data))
		var parsed struct {
			Type  string `json:"type"`
			Input string `json:"input"`
			Data  string `json:"data"`
		}
		if json.Unmarshal(data, &parsed) == nil && (parsed.Input != "" || parsed.Data != "") {
			input = strings.TrimSpace(parsed.Input + parsed.Data)
		}
		if input == "" {
			continue
		}
		if teamRoleRank(role) < teamRoleRank(store.TeamRoleMember) {
			sub.send(AgentMessage{Type: "event", Event: "console", ServerID: srv.ID,
				Line: "[omeluvo] viewers are read-only; console input needs the member role"})
			continue
		}
		if !s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "console_input", Server: s.specFor(srv), Input: input}) {
			sub.send(AgentMessage{Type: "event", Event: "console", ServerID: srv.ID,
				Line: "[omeluvo] agent is offline; command not delivered"})
		}
	}
}

// shortID mirrors the agent's deterministic container naming.
func shortID(id string) string {
	short := strings.ReplaceAll(id, "-", "")
	if len(short) > 16 {
		short = short[:16]
	}
	return short
}

// mainAlias is the main container's alias on the shared proxy network.
func mainAlias(serverID string) string { return "oz-" + shortID(serverID) + "-main" }

// proxyRoutesForNode builds the full Caddy route set for a VPS.
func (s *Server) proxyRoutesForNode(nodeID string) []ProxyRoute {
	routes := []ProxyRoute{}
	for _, d := range s.store.ListDomainsByNode(nodeID) {
		srv, ok := s.store.ServerByID(d.ServerID)
		if !ok {
			continue
		}
		main, ok := srv.Stack.MainService()
		if !ok || main.ContainerPort == 0 {
			continue
		}
		routes = append(routes, ProxyRoute{
			Domain:   d.Hostname,
			Upstream: fmt.Sprintf("%s:%d", mainAlias(srv.ID), main.ContainerPort),
			ServerID: srv.ID,
		})
	}
	return routes
}

// syncProxy pushes the node's full domain route set to its agent.
func (s *Server) syncProxy(nodeID, serverID string) bool {
	return s.hub.SendCommand(nodeID, AgentCommand{
		Action: "proxy_sync",
		Server: ServerSpec{ID: serverID},
		Routes: s.proxyRoutesForNode(nodeID),
	})
}

// resolvePlaceholders substitutes ${SECRET:k}, ${ENV:k}, ${DOMAIN},
// ${APP_NAME} in stack env values.
func resolvePlaceholders(value string, srv store.Server, domain string) string {
	out := value
	for k, v := range srv.Secrets {
		out = strings.ReplaceAll(out, "${SECRET:"+k+"}", v)
	}
	for k, v := range srv.Env {
		out = strings.ReplaceAll(out, "${ENV:"+k+"}", v)
	}
	if domain == "" {
		domain = "localhost" // templates like Ghost reject an empty url host
	}
	out = strings.ReplaceAll(out, "${DOMAIN}", domain)
	out = strings.ReplaceAll(out, "${APP_NAME}", srv.Name)
	return out
}

// specFor builds the resolved agent stack spec for a stored app.
func (s *Server) specFor(srv store.Server) ServerSpec {
	srv.Secrets = s.decryptSecretsMap(srv.Secrets)
	srv.Env = s.decryptEnvMap(srv.Env) // encrypted at rest (audit #69)
	stack := srv.Stack
	if len(stack.Services) == 0 {
		// Phase 1 rows: synthesize a single-service stack from the template.
		if tpl, ok := s.store.TemplateByID(srv.TemplateID); ok {
			stack = tpl.Stack
		}
	}
	domains := s.store.ListDomainsByServer(srv.ID)
	domainNames := make([]string, 0, len(domains))
	for _, d := range domains {
		domainNames = append(domainNames, d.Hostname)
	}
	primaryDomain := ""
	if len(domainNames) > 0 {
		primaryDomain = domainNames[0]
	}
	services := make([]ServiceSpec, 0, len(stack.Services))
	var mainSpec ServiceSpec
	for _, svc := range stack.Services {
		env := map[string]string{}
		for k, v := range svc.Env {
			env[k] = resolvePlaceholders(v, srv, primaryDomain)
		}
		if svc.Main {
			// User env vars apply to the main service (custom images rely
			// on this; catalog vars are already referenced via ${ENV:}).
			for k, v := range srv.Env {
				if _, exists := env[k]; !exists {
					env[k] = v
				}
			}
		}
		spec := ServiceSpec{
			Name: svc.Name, Image: svc.Image, Env: env, Command: svc.Command,
			Volumes: svc.Volumes, ContainerPort: svc.ContainerPort,
			Main: svc.Main, DependsOn: svc.DependsOn,
		}
		services = append(services, spec)
		if svc.Main {
			mainSpec = spec
		}
	}
	if mainSpec.Name == "" && len(services) > 0 {
		mainSpec = services[0]
	}
	return ServerSpec{
		ID: srv.ID, Name: srv.Name, Image: mainSpec.Image, Env: mainSpec.Env,
		MemoryMB: srv.MemoryMB, CPULimit: srv.CPULimit, Port: srv.Port,
		ContainerPort: mainSpec.ContainerPort, Protocol: srv.Protocol,
		ContainerID: srv.ContainerID, Services: services, Domains: domainNames,
	}
}
