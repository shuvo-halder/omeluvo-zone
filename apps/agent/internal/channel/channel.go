// Package channel is the agent's outbound WebSocket link to the panel
// (wss:// in production) plus the server manager that executes panel
// commands against Docker. Protocol mirrors apps/api/internal/httpapi/hub.go.
package channel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/agent/internal/docker"
	"github.com/omeluvo-zone/agent/internal/sysinfo"
)

// ServerSpec mirrors the API's container spec.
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

// Command is a panel -> agent message.
type Command struct {
	Type      string     `json:"type"`
	CommandID string     `json:"command_id"`
	Action    string     `json:"action"`
	Server    ServerSpec `json:"server"`
	Input     string     `json:"input,omitempty"`
}

// Stats mirrors the API stats shape.
type Stats struct {
	CPUPercent float64 `json:"cpu_percent"`
	MemoryMB   float64 `json:"memory_mb"`
	MemoryPct  float64 `json:"memory_percent"`
	NetRxMB    float64 `json:"net_rx_mb"`
	NetTxMB    float64 `json:"net_tx_mb"`
}

// Message is an agent -> panel message.
type Message struct {
	Type         string           `json:"type"`
	Event        string           `json:"event,omitempty"`
	AgentVersion string           `json:"agent_version,omitempty"`
	Capacity     sysinfo.Capacity `json:"capacity,omitempty"`
	ServerID     string           `json:"server_id,omitempty"`
	Status       string           `json:"status,omitempty"`
	ContainerID  string           `json:"container_id,omitempty"`
	Line         string           `json:"line,omitempty"`
	Stats        *Stats           `json:"stats,omitempty"`
	CommandID    string           `json:"command_id,omitempty"`
	OK           *bool            `json:"ok,omitempty"`
	Error        string           `json:"error,omitempty"`
}

func boolPtr(b bool) *bool { return &b }

// Manager executes commands against Docker and emits events.
type Manager struct {
	docker *docker.Client
	logger *slog.Logger
	emit   func(Message)

	mu       sync.Mutex
	logStops map[string]context.CancelFunc
}

// NewManager builds a Manager; emit must be safe for concurrent use.
func NewManager(d *docker.Client, logger *slog.Logger, emit func(Message)) *Manager {
	return &Manager{docker: d, logger: logger, emit: emit, logStops: map[string]context.CancelFunc{}}
}

func (m *Manager) result(cmd Command, status, containerID string, err error) {
	msg := Message{Type: "event", Event: "command_result", ServerID: cmd.Server.ID,
		Status: status, ContainerID: containerID, CommandID: cmd.CommandID, OK: boolPtr(err == nil)}
	if err != nil {
		msg.Error = err.Error()
		if status == "" {
			msg.Status = "error"
		}
		m.logger.Error("command failed", "action", cmd.Action, "server", cmd.Server.ID, "error", err)
	}
	m.emit(msg)
}

// containerID resolves the Docker ID: stored ID, else deterministic name.
func (m *Manager) containerID(ctx context.Context, spec ServerSpec) (string, error) {
	if spec.ContainerID != "" {
		if id, _, err := m.docker.Inspect(ctx, spec.ContainerID); err == nil {
			return id, nil
		}
	}
	id, _, err := m.docker.Inspect(ctx, docker.ContainerName(spec.ID))
	return id, err
}

// Handle executes one panel command (long ops run in the caller's goroutine;
// the channel dispatches each command on its own goroutine).
func (m *Manager) Handle(ctx context.Context, cmd Command) {
	spec := cmd.Server
	switch cmd.Action {
	case "create":
		if err := m.docker.EnsureImage(ctx, spec.Image); err != nil {
			m.result(cmd, "error", "", err)
			return
		}
		id, err := m.docker.Create(ctx, docker.Spec{
			ServerID: spec.ID, Name: spec.Name, Image: spec.Image, Env: spec.Env,
			MemoryMB: spec.MemoryMB, CPULimit: spec.CPULimit, Port: spec.Port, Protocol: spec.Protocol,
		})
		if err != nil {
			m.result(cmd, "error", "", err)
			return
		}
		if err := m.docker.Start(ctx, id); err != nil {
			m.result(cmd, "error", id, err)
			return
		}
		m.attachLogs(spec.ID, id)
		m.result(cmd, "online", id, nil)
	case "start", "restart":
		id, err := m.containerID(ctx, spec)
		if err != nil {
			// Container gone (e.g. node rebuilt): recreate from spec.
			cmd.Action = "create"
			m.Handle(ctx, cmd)
			return
		}
		if cmd.Action == "start" {
			err = m.docker.Start(ctx, id)
		} else {
			err = m.docker.Restart(ctx, id, 30)
		}
		if err == nil {
			m.attachLogs(spec.ID, id)
		}
		m.result(cmd, statusOr(err, "online"), id, err)
	case "stop":
		id, err := m.containerID(ctx, spec)
		if err == nil {
			err = m.docker.Stop(ctx, id, 30)
		}
		m.result(cmd, statusOr(err, "offline"), id, err)
	case "kill":
		id, err := m.containerID(ctx, spec)
		if err == nil {
			err = m.docker.Kill(ctx, id)
		}
		m.result(cmd, statusOr(err, "offline"), id, err)
	case "remove":
		m.detachLogs(spec.ID)
		id, err := m.containerID(ctx, spec)
		if err == nil {
			err = m.docker.Remove(ctx, id, false)
		} else {
			err = nil // already gone
		}
		if err == nil {
			err = m.docker.RemoveVolumeByServer(ctx, spec.ID)
		}
		m.result(cmd, "offline", id, err)
	case "console_attach":
		if id, err := m.containerID(ctx, spec); err == nil {
			m.attachLogs(spec.ID, id)
			if _, status, err := m.docker.Inspect(ctx, id); err == nil {
				m.emit(Message{Type: "event", Event: "status", ServerID: spec.ID,
					Status: mapDockerStatus(status), ContainerID: id})
			}
		}
	case "console_input":
		id, err := m.containerID(ctx, spec)
		if err == nil {
			err = m.docker.SendStdin(ctx, id, cmd.Input)
		}
		if err != nil {
			m.emit(Message{Type: "event", Event: "console", ServerID: spec.ID,
				Line: "[omeluvo] could not deliver command: " + err.Error()})
		}
	case "stats":
		id, err := m.containerID(ctx, spec)
		if err != nil {
			return
		}
		st, err := m.docker.Stats(ctx, id)
		if err != nil {
			return
		}
		m.emit(Message{Type: "event", Event: "stats", ServerID: spec.ID, Stats: &Stats{
			CPUPercent: st.CPUPercent, MemoryMB: st.MemoryMB, MemoryPct: st.MemoryPct,
			NetRxMB: st.NetRxMB, NetTxMB: st.NetTxMB,
		}})
	default:
		m.logger.Warn("unknown command action", "action", cmd.Action)
	}
}

func statusOr(err error, ok string) string {
	if err != nil {
		return "error"
	}
	return ok
}

func mapDockerStatus(s string) string {
	switch s {
	case "running":
		return "online"
	case "created", "restarting":
		return "starting"
	case "paused", "exited", "dead":
		return "offline"
	default:
		return "offline"
	}
}

// attachLogs (re)starts log streaming for a server.
func (m *Manager) attachLogs(serverID, containerID string) {
	m.detachLogs(serverID)
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.logStops[serverID] = cancel
	m.mu.Unlock()
	go func() {
		err := m.docker.StreamLogs(ctx, containerID, 100, func(line string) {
			m.emit(Message{Type: "event", Event: "console", ServerID: serverID, Line: line})
		})
		if err != nil && ctx.Err() == nil {
			m.logger.Warn("log stream ended", "server", serverID, "error", err)
		}
		// Reflect final container state when the stream ends (stop/exit).
		if ctx.Err() == nil {
			if _, status, err := m.docker.Inspect(context.Background(), containerID); err == nil {
				m.emit(Message{Type: "event", Event: "status", ServerID: serverID,
					Status: mapDockerStatus(status), ContainerID: containerID})
			}
		}
	}()
}

func (m *Manager) detachLogs(serverID string) {
	m.mu.Lock()
	if cancel, ok := m.logStops[serverID]; ok {
		cancel()
		delete(m.logStops, serverID)
	}
	m.mu.Unlock()
}

// --- WebSocket client ------------------------------------------------------

// Config for the panel channel.
type Config struct {
	PanelURL     string
	AgentToken   string
	AgentVersion string
	DockerSocket string
	// Optional TLS: custom CA for the panel, client cert/key for mTLS.
	TLSCAFile   string
	TLSCertFile string
	TLSKeyFile  string
}

func wsURL(panelURL string) string {
	u := strings.TrimRight(panelURL, "/")
	u = strings.Replace(u, "https://", "wss://", 1)
	u = strings.Replace(u, "http://", "ws://", 1)
	return u + "/api/v1/agent/ws"
}

func (cfg Config) tlsConfig() (*tls.Config, error) {
	if cfg.TLSCAFile == "" && cfg.TLSCertFile == "" {
		return nil, nil
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.TLSCAFile != "" {
		pem, err := os.ReadFile(cfg.TLSCAFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("TLS CA file %s: no certificates parsed", cfg.TLSCAFile)
		}
		tlsCfg.RootCAs = pool
	}
	if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			return nil, err
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}
	return tlsCfg, nil
}

var errUnauthorized = errors.New("panel rejected agent credential (401); delete the state file and re-join")

// Run connects to the panel and serves commands until ctx ends, reconnecting
// with exponential backoff + jitter. A 401 is fatal (dead credential).
func Run(ctx context.Context, cfg Config, logger *slog.Logger) error {
	backoff := time.Second
	for {
		err := serveOnce(ctx, cfg, logger)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errUnauthorized) {
			return err
		}
		jitter := time.Duration(rand.Int63n(int64(backoff / 2)))
		logger.Warn("panel channel disconnected; reconnecting", "error", err, "in", (backoff + jitter).String())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff + jitter):
		}
		if backoff < 60*time.Second {
			backoff *= 2
		}
	}
}

func serveOnce(ctx context.Context, cfg Config, logger *slog.Logger) error {
	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	tlsCfg, err := cfg.tlsConfig()
	if err != nil {
		return err
	}
	dialer.TLSClientConfig = tlsCfg
	header := http.Header{"Authorization": {"Bearer " + cfg.AgentToken}}
	ws, resp, err := dialer.DialContext(ctx, wsURL(cfg.PanelURL), header)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return errUnauthorized
		}
		return fmt.Errorf("dial panel: %w", err)
	}
	defer ws.Close()
	logger.Info("connected to panel channel", "url", wsURL(cfg.PanelURL))

	var writeMu sync.Mutex
	emit := func(msg Message) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := ws.WriteJSON(msg); err != nil {
			logger.Warn("channel write failed", "error", err)
		}
	}
	manager := NewManager(docker.New(cfg.DockerSocket), logger, emit)
	if err := docker.New(cfg.DockerSocket).Ping(ctx); err != nil {
		logger.Warn("docker daemon not reachable yet; server commands will fail until it is up",
			"socket", cfg.DockerSocket, "error", err)
	}

	info := sysinfo.Collect()
	emit(Message{Type: "hello", AgentVersion: cfg.AgentVersion, Capacity: info.Capacity})

	done := make(chan struct{})
	defer close(done)
	go func() { // heartbeat + close on ctx cancel
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				_ = ws.Close()
				return
			case <-done:
				return
			case <-ticker.C:
				info := sysinfo.Collect()
				emit(Message{Type: "heartbeat", AgentVersion: cfg.AgentVersion, Capacity: info.Capacity})
			}
		}
	}()

	ws.SetReadLimit(1 << 20)
	for {
		var cmd Command
		if err := ws.ReadJSON(&cmd); err != nil {
			return err
		}
		if cmd.Type != "command" {
			continue
		}
		go manager.Handle(ctx, cmd)
	}
}
