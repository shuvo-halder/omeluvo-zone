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
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// ServerSpec is the container spec sent to the agent.
type ServerSpec struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Image       string            `json:"image"`
	Env         map[string]string `json:"env"`
	MemoryMB    int               `json:"memory_mb"`
	CPULimit    int               `json:"cpu_limit"`
	Port        int               `json:"port"`
	Protocol    string            `json:"protocol"`
	ContainerID string            `json:"container_id,omitempty"`
}

// AgentCommand is an API -> agent message.
type AgentCommand struct {
	Type      string     `json:"type"`
	CommandID string     `json:"command_id"`
	Action    string     `json:"action"`
	Server    ServerSpec `json:"server"`
	Input     string     `json:"input,omitempty"`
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
	Type         string         `json:"type"`
	Event        string         `json:"event,omitempty"`
	AgentVersion string         `json:"agent_version,omitempty"`
	Capacity     store.Capacity `json:"capacity,omitempty"`
	ServerID     string         `json:"server_id,omitempty"`
	Status       string         `json:"status,omitempty"`
	ContainerID  string         `json:"container_id,omitempty"`
	Line         string         `json:"line,omitempty"`
	Stats        *ServerStats   `json:"stats,omitempty"`
	CommandID    string         `json:"command_id,omitempty"`
	OK           *bool          `json:"ok,omitempty"`
	Error        string         `json:"error,omitempty"`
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
}

func (c *consoleSub) send(v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = c.ws.WriteJSON(v)
}

// Hub tracks connected agents, console subscribers and last-known stats.
type Hub struct {
	mu     sync.RWMutex
	agents map[string]*agentConn // nodeID -> conn
	subs   map[string]map[*consoleSub]bool
	stats  map[string]ServerStats
}

func NewHub() *Hub {
	return &Hub{
		agents: map[string]*agentConn{},
		subs:   map[string]map[*consoleSub]bool{},
		stats:  map[string]ServerStats{},
	}
}

// AgentOnline reports whether an agent WS is currently connected.
func (h *Hub) AgentOnline(nodeID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.agents[nodeID]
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

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool {
		// Auth is by bearer token/cookie, not origin; the panel origin is
		// enforced by CORS for REST. Agents are non-browser clients.
		return true
	},
}

// handleAgentWS upgrades an authenticated agent connection.
func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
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
	ws, err := wsUpgrader.Upgrade(w, r, nil)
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
	_ = s.store.UpdateNodeHeartbeat(node.ID, node.AgentVersion, node.Capacity, time.Now().UTC())
	s.logger.Printf("agent connected node=%s name=%s", node.ID, node.Name)
	defer func() {
		s.hub.mu.Lock()
		if s.hub.agents[node.ID] == conn {
			delete(s.hub.agents, node.ID)
		}
		s.hub.mu.Unlock()
		_ = s.store.SetNodeStatus(node.ID, store.NodeStatusOffline)
		_ = ws.Close()
		s.logger.Printf("agent disconnected node=%s", node.ID)
	}()

	ws.SetReadLimit(1 << 20)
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
	case "event":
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
			if msg.Status != "" {
				_ = s.store.UpdateServerState(msg.ServerID, msg.Status, msg.ContainerID)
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
// forwards command input to the agent. Auth: Bearer, cookie, or ?token=
// (browsers cannot set WS headers).
func (s *Server) handleServerConsoleWS(w http.ResponseWriter, r *http.Request) {
	if bearerToken(r) == "" && r.URL.Query().Get("token") != "" {
		r.Header.Set("Authorization", "Bearer "+r.URL.Query().Get("token"))
	}
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	srv, ok := s.store.ServerByID(r.PathValue("id"))
	if !ok || srv.OwnerID != user.ID {
		writeError(w, http.StatusNotFound, "not_found", "Server not found.")
		return
	}
	ws, err := wsUpgrader.Upgrade(w, r, nil)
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
		if !s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "console_input", Server: s.specFor(srv), Input: input}) {
			sub.send(AgentMessage{Type: "event", Event: "console", ServerID: srv.ID,
				Line: "[omeluvo] agent is offline; command not delivered"})
		}
	}
}

// specFor builds the agent container spec for a stored server.
func (s *Server) specFor(srv store.Server) ServerSpec {
	image := ""
	if tpl, ok := s.store.TemplateByID(srv.TemplateID); ok {
		image = tpl.DockerImage
	}
	return ServerSpec{
		ID: srv.ID, Name: srv.Name, Image: image, Env: srv.Env,
		MemoryMB: srv.MemoryMB, CPULimit: srv.CPULimit, Port: srv.Port,
		Protocol: srv.Protocol, ContainerID: srv.ContainerID,
	}
}
