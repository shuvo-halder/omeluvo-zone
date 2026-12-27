// Package channel is the agent's outbound WebSocket link to the panel
// (wss:// in production) plus the server manager that executes panel
// commands against Docker. Protocol mirrors apps/api/internal/httpapi/hub.go.
package channel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/agent/internal/docker"
	"github.com/omeluvo-zone/agent/internal/hosttools"
	"github.com/omeluvo-zone/agent/internal/sysinfo"
)

// ServiceSpec mirrors one resolved container in an app stack.
type ServiceSpec struct {
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Env           map[string]string `json:"env,omitempty"`
	Command       []string          `json:"command,omitempty"`
	Volumes       []VolumeDef       `json:"volumes,omitempty"`
	ContainerPort int               `json:"container_port,omitempty"`
	Main          bool              `json:"main,omitempty"`
	DependsOn     []string          `json:"depends_on,omitempty"`
}

// VolumeDef mirrors the API volume definition.
type VolumeDef struct {
	Name  string `json:"name"`
	Mount string `json:"mount"`
}

// ProxyRoute mirrors one domain -> upstream mapping for Caddy.
type ProxyRoute struct {
	Domain   string `json:"domain"`
	Upstream string `json:"upstream"`
	ServerID string `json:"server_id"`
}

// ServerSpec mirrors the API's app stack spec.
type ServerSpec struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Env           map[string]string `json:"env"`
	MemoryMB      int               `json:"memory_mb"`
	CPULimit      int               `json:"cpu_limit"`
	Port          int               `json:"port"`
	ContainerPort int               `json:"container_port,omitempty"`
	Protocol      string            `json:"protocol"`
	ContainerID   string            `json:"container_id,omitempty"`
	Services      []ServiceSpec     `json:"services,omitempty"`
	Domains       []string          `json:"domains,omitempty"`
}

// Command is a panel -> agent message.
type Command struct {
	Type      string          `json:"type"`
	CommandID string          `json:"command_id"`
	Action    string          `json:"action"`
	Server    ServerSpec      `json:"server"`
	Input     string          `json:"input,omitempty"`
	Routes    []ProxyRoute    `json:"routes,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"` // Phase 3 action params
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
	Type         string `json:"type"`
	Event        string `json:"event,omitempty"`
	AgentVersion string `json:"agent_version,omitempty"`
	// OS/Arch/Hostname ride hello+heartbeat so existing nodes stop
	// reporting bare "linux" after an agent upgrade (#70).
	OS          string           `json:"os,omitempty"`
	Arch        string           `json:"arch,omitempty"`
	Hostname    string           `json:"hostname,omitempty"`
	Capacity    sysinfo.Capacity `json:"capacity,omitempty"`
	ServerID    string           `json:"server_id,omitempty"`
	Status      string           `json:"status,omitempty"`
	ContainerID string           `json:"container_id,omitempty"`
	Line        string           `json:"line,omitempty"`
	Stats       *Stats           `json:"stats,omitempty"`
	CommandID   string           `json:"command_id,omitempty"`
	OK          *bool            `json:"ok,omitempty"`
	Error       string           `json:"error,omitempty"`
	Domain      string           `json:"domain,omitempty"`
	ProxyStatus string           `json:"proxy_status,omitempty"`
	Data        json.RawMessage  `json:"data,omitempty"`     // Phase 3 result payload
	DataB64     string           `json:"data_b64,omitempty"` // terminal/backup stream chunk
	Seq         int64            `json:"seq,omitempty"`      // backup download chunk sequence
	SessionID   string           `json:"session_id,omitempty"`
	Metrics     *sysinfo.Metrics `json:"metrics,omitempty"`
	AppMetrics  []AppMetric      `json:"app_metrics,omitempty"`
}

// AppMetric is one app's stats sample in a heartbeat.
type AppMetric struct {
	ServerID string `json:"server_id"`
	Stats    Stats  `json:"stats"`
}

func boolPtr(b bool) *bool { return &b }

// Manager executes commands against Docker and emits events.
type Manager struct {
	docker *docker.Client
	logger *slog.Logger
	emit   func(Message)

	// proxyAdminURL is Caddy's admin API (published on 127.0.0.1 only).
	proxyAdminURL string
	// portFree reports whether a host TCP port can be bound (conflict check).
	portFree func(port int) bool
	http     *http.Client

	mu            sync.Mutex
	logStops      map[string]context.CancelFunc
	terminals     map[string]*termSession
	hostTerminals map[string]*hostTermSession
	backupDirPath string           // test override; env OZ_BACKUP_DIR otherwise
	hostTools     *hosttools.Tools // audit #12; lazy default, test override
	// Audit #13 readiness/deploy test overrides (zero = defaults).
	readinessTimeout time.Duration
	readinessPoll    time.Duration
	dialTCP          func(ctx context.Context, addr string) error
	deployRunner     hosttools.Runner

	// Agent self-update (update.go). Hooks are test overrides; nil =
	// production defaults (os.Executable, exit for systemd restart).
	updateMu      sync.Mutex
	updateExePath func() (string, error)
	updateRestart func()
	updateHTTP    *http.Client
}

// NewManager builds a Manager; emit must be safe for concurrent use.
func NewManager(d *docker.Client, logger *slog.Logger, emit func(Message)) *Manager {
	return &Manager{
		docker: d, logger: logger, emit: emit,
		proxyAdminURL: "http://127.0.0.1:2019",
		portFree:      hostPortFree,
		http:          &http.Client{Timeout: 10 * time.Second},
		logStops:      map[string]context.CancelFunc{},
	}
}

func hostPortFree(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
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

// --- stack naming ----------------------------------------------------------

func shortID(id string) string {
	short := strings.ReplaceAll(id, "-", "")
	if len(short) > 16 {
		short = short[:16]
	}
	return short
}

func appNetwork(serverID string) string { return "oz-" + shortID(serverID) + "-net" }
func serviceContainer(serverID, service string) string {
	return "oz-" + shortID(serverID) + "-" + service
}
func mainAlias(serverID string) string { return "oz-" + shortID(serverID) + "-main" }
func serviceVolume(serverID, volume string) string {
	return "oz-" + shortID(serverID) + "-" + volume
}

const proxyNetwork = "oz-proxy"
const proxyContainer = "oz-proxy"

// services returns the stack, synthesizing a single service for Phase 1 specs.
func services(spec ServerSpec) []ServiceSpec {
	if len(spec.Services) > 0 {
		return spec.Services
	}
	return []ServiceSpec{{
		Name: "main", Image: spec.Image, Env: spec.Env, Main: true,
		ContainerPort: spec.ContainerPort,
		Volumes:       []VolumeDef{{Name: "data", Mount: "/data"}},
	}}
}

func mainService(spec ServerSpec) ServiceSpec {
	for _, svc := range services(spec) {
		if svc.Main {
			return svc
		}
	}
	return services(spec)[0]
}

// orderedServices sorts dependencies before dependents (stable, small n).
func orderedServices(svcs []ServiceSpec) []ServiceSpec {
	done := map[string]bool{}
	out := make([]ServiceSpec, 0, len(svcs))
	for len(out) < len(svcs) {
		progressed := false
		for _, svc := range svcs {
			if done[svc.Name] {
				continue
			}
			ready := true
			for _, dep := range svc.DependsOn {
				if !done[dep] {
					ready = false
				}
			}
			if ready {
				out = append(out, svc)
				done[svc.Name] = true
				progressed = true
			}
		}
		if !progressed { // cycle/missing dep: append the rest as-is
			for _, svc := range svcs {
				if !done[svc.Name] {
					out = append(out, svc)
					done[svc.Name] = true
				}
			}
		}
	}
	return out
}

// dockerSpec builds the Engine spec for one service. Resource limits apply
// to the main service; dependencies get half the memory (min 256MB).
func (m *Manager) dockerSpec(spec ServerSpec, svc ServiceSpec) docker.Spec {
	volumes := make([]docker.VolumeBind, 0, len(svc.Volumes))
	for _, v := range svc.Volumes {
		volumes = append(volumes, docker.VolumeBind{
			Volume: serviceVolume(spec.ID, v.Name), Mount: v.Mount,
		})
	}
	memoryMB := spec.MemoryMB
	cpuLimit := spec.CPULimit
	if !svc.Main {
		memoryMB = spec.MemoryMB / 2
		if memoryMB < 256 {
			memoryMB = 256
		}
	}
	ds := docker.Spec{
		ServerID: spec.ID, Name: spec.Name,
		ContainerName: serviceContainer(spec.ID, svc.Name),
		Image:         svc.Image, Env: svc.Env, Command: svc.Command,
		MemoryMB: memoryMB, CPULimit: cpuLimit,
		ContainerPort: svc.ContainerPort, Protocol: spec.Protocol,
		Volumes: volumes, Network: appNetwork(spec.ID), Alias: svc.Name,
		Labels: map[string]string{"omeluvo.zone/service": svc.Name},
	}
	if svc.Main {
		ds.Port = spec.Port // host port (0 = private)
		ds.ProxyNetwork = proxyNetwork
		ds.ProxyAlias = mainAlias(spec.ID)
	}
	return ds
}

// createStack (re)creates all containers, keeping volumes. Returns main ID.
func (m *Manager) createStack(ctx context.Context, spec ServerSpec) (string, error) {
	if err := m.docker.EnsureNetwork(ctx, proxyNetwork); err != nil {
		return "", fmt.Errorf("proxy network: %w", err)
	}
	if err := m.docker.EnsureNetwork(ctx, appNetwork(spec.ID)); err != nil {
		return "", fmt.Errorf("app network: %w", err)
	}
	mainID := ""
	degraded := ""
	byName := map[string]ServiceSpec{}
	for _, svc := range services(spec) {
		byName[svc.Name] = svc
	}
	for _, svc := range orderedServices(services(spec)) {
		// Wait for dependencies to be ready before starting dependents
		// (audit #13); a timeout marks the app degraded but does not
		// block startup — the app may retry its DB connection.
		for _, dep := range svc.DependsOn {
			if depSvc, ok := byName[dep]; ok {
				if reason := m.waitServiceReady(ctx, spec, depSvc); reason != "" && degraded == "" {
					degraded = reason
				}
			}
		}
		// Pull policy always (#70): redeploy must fetch the current
		// digest for mutable tags, not reuse a stale local image.
		if err := m.docker.PullImage(ctx, svc.Image); err != nil {
			return mainID, err
		}
		id, err := m.docker.Create(ctx, m.dockerSpec(spec, svc))
		if err != nil {
			return mainID, fmt.Errorf("create %s: %w", svc.Name, err)
		}
		if err := m.docker.Start(ctx, id); err != nil {
			return mainID, fmt.Errorf("start %s: %w", svc.Name, err)
		}
		if svc.Main {
			mainID = id
		}
	}
	if mainID == "" {
		main := mainService(spec)
		id, _, err := m.docker.Inspect(ctx, serviceContainer(spec.ID, main.Name))
		if err != nil {
			return "", err
		}
		mainID = id
	}
	// App is online only once the main service is ready.
	if reason := m.waitServiceReady(ctx, spec, mainService(spec)); reason != "" && degraded == "" {
		degraded = reason
	}
	if degraded != "" {
		return mainID, &degradedError{reason: degraded}
	}
	return mainID, nil
}

// stackStatus aggregates container states into one app status.
func (m *Manager) stackStatus(ctx context.Context, spec ServerSpec) (string, string) {
	main := mainService(spec)
	mainID, mainState, mainErr := m.docker.Inspect(ctx, serviceContainer(spec.ID, main.Name))
	if mainErr != nil {
		// Phase 1 single-container naming fallback.
		if id, state, err := m.docker.Inspect(ctx, docker.ContainerName(spec.ID)); err == nil {
			return mapDockerStatus(state), id
		}
		return "offline", ""
	}
	if mainState == "running" {
		return "online", mainID
	}
	if mainState == "created" || mainState == "restarting" {
		return "starting", mainID
	}
	// Main stopped: error only if a dependency is still running (crash),
	// otherwise the whole stack is simply offline.
	for _, svc := range services(spec) {
		if svc.Main {
			continue
		}
		if _, state, err := m.docker.Inspect(ctx, serviceContainer(spec.ID, svc.Name)); err == nil && state == "running" {
			return "error", mainID
		}
	}
	return "offline", mainID
}

func (m *Manager) mainContainerID(ctx context.Context, spec ServerSpec) (string, error) {
	main := mainService(spec)
	if id, _, err := m.docker.Inspect(ctx, serviceContainer(spec.ID, main.Name)); err == nil {
		return id, nil
	}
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
		mainID, err := m.createStack(ctx, spec)
		if mainID != "" {
			m.attachLogs(spec.ID, mainID)
		}
		if isDegraded(err) {
			m.result(cmd, "degraded", mainID, err)
		} else {
			m.result(cmd, statusOr(err, "online"), mainID, err)
		}
	case "start", "restart", "stop", "kill":
		err := m.powerStack(ctx, spec, cmd.Action)
		if err != nil && !isDegraded(err) && (cmd.Action == "start" || cmd.Action == "restart") {
			// Containers gone (e.g. VPS rebuilt): recreate from spec.
			mainID, cerr := m.createStack(ctx, spec)
			if mainID != "" {
				m.attachLogs(spec.ID, mainID)
			}
			if isDegraded(cerr) {
				m.result(cmd, "degraded", mainID, cerr)
			} else {
				m.result(cmd, statusOr(cerr, "online"), mainID, cerr)
			}
			return
		}
		if isDegraded(err) {
			_, mainID := m.stackStatus(ctx, spec)
			m.attachLogs(spec.ID, mainID)
			m.result(cmd, "degraded", mainID, err)
			return
		}
		status, mainID := m.stackStatus(ctx, spec)
		if err == nil && (cmd.Action == "start" || cmd.Action == "restart") {
			m.attachLogs(spec.ID, mainID)
			status = "online"
		}
		if err == nil && (cmd.Action == "stop" || cmd.Action == "kill") {
			status = "offline"
		}
		m.result(cmd, statusOr(err, status), mainID, err)
	case "remove":
		m.detachLogs(spec.ID)
		var firstErr error
		svcs := orderedServices(services(spec))
		for i := len(svcs) - 1; i >= 0; i-- {
			name := serviceContainer(spec.ID, svcs[i].Name)
			if id, _, err := m.docker.Inspect(ctx, name); err == nil {
				if err := m.docker.Remove(ctx, id, false); err != nil && firstErr == nil {
					firstErr = err
				}
			}
			for _, v := range svcs[i].Volumes {
				_ = m.docker.RemoveVolume(ctx, serviceVolume(spec.ID, v.Name))
			}
		}
		// Phase 1 leftovers.
		if id, _, err := m.docker.Inspect(ctx, docker.ContainerName(spec.ID)); err == nil {
			_ = m.docker.Remove(ctx, id, false)
		}
		_ = m.docker.RemoveVolumeByServer(ctx, spec.ID)
		_ = m.docker.RemoveNetwork(ctx, appNetwork(spec.ID))
		m.result(cmd, "offline", "", firstErr)
	case "console_attach":
		if id, err := m.mainContainerID(ctx, spec); err == nil {
			m.attachLogs(spec.ID, id)
			status, _ := m.stackStatus(ctx, spec)
			m.emit(Message{Type: "event", Event: "status", ServerID: spec.ID,
				Status: status, ContainerID: id})
		}
	case "console_input":
		id, err := m.mainContainerID(ctx, spec)
		if err == nil {
			err = m.docker.SendStdin(ctx, id, cmd.Input)
		}
		if err != nil {
			m.emit(Message{Type: "event", Event: "console", ServerID: spec.ID,
				Line: "[omeluvo] could not deliver command: " + err.Error()})
		}
	case "stats":
		id, err := m.mainContainerID(ctx, spec)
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
	case "proxy_sync":
		m.handleProxySync(ctx, cmd)
	case "file_op":
		m.handleFileOp(ctx, cmd)
	case "backup_create":
		m.handleBackupCreate(ctx, cmd)
	case "backup_restore":
		m.handleBackupRestore(ctx, cmd)
	case "backup_delete":
		m.handleBackupDelete(ctx, cmd)
	case "backup_download":
		m.handleBackupDownload(ctx, cmd)
	case "exec_command":
		m.handleExecCommand(ctx, cmd)
	case "terminal_start":
		m.handleTerminalStart(ctx, cmd)
	case "terminal_input":
		m.handleTerminalInput(cmd)
	case "terminal_resize":
		m.handleTerminalResize(ctx, cmd)
	case "terminal_close":
		m.handleTerminalClose(cmd)
	case "host_exec":
		m.handleHostExec(ctx, cmd)
	case "host_terminal_start":
		m.handleHostTerminalStart(cmd)
	case "host_terminal_input":
		m.handleHostTerminalInput(cmd)
	case "host_terminal_resize":
		m.handleHostTerminalResize(cmd)
	case "host_terminal_close":
		m.handleHostTerminalClose(cmd)
	case "host_firewall_list", "host_firewall_add", "host_firewall_remove":
		m.handleHostFirewall(ctx, cmd)
	case "host_ssh_keys_list", "host_ssh_key_add", "host_ssh_key_remove":
		m.handleHostSSHKeys(cmd)
	case "git_deploy":
		m.handleGitDeploy(ctx, cmd)
	case "service_status":
		m.handleServiceStatus(ctx, cmd)
	case "agent_update":
		m.handleAgentUpdate(ctx, cmd)
	default:
		m.logger.Warn("unknown command action", "action", cmd.Action)
	}
}

// powerStack applies a power action to every service (deps first on start,
// reverse on stop).
func (m *Manager) powerStack(ctx context.Context, spec ServerSpec, action string) error {
	svcs := orderedServices(services(spec))
	if action == "stop" || action == "kill" {
		for i, j := 0, len(svcs)-1; i < j; i, j = i+1, j-1 {
			svcs[i], svcs[j] = svcs[j], svcs[i]
		}
	}
	var firstErr error
	anyFound := false
	missing := ""
	for _, svc := range svcs {
		id, _, err := m.docker.Inspect(ctx, serviceContainer(spec.ID, svc.Name))
		if err != nil {
			if missing == "" {
				missing = svc.Name
			}
			continue
		}
		anyFound = true
		switch action {
		case "start":
			err = m.docker.Start(ctx, id)
		case "restart":
			err = m.docker.Restart(ctx, id, 30)
		case "stop":
			err = m.docker.Stop(ctx, id, 30)
		case "kill":
			err = m.docker.Kill(ctx, id)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if !anyFound {
		return fmt.Errorf("no containers found for app")
	}
	if missing != "" && (action == "start" || action == "restart") {
		// Partial stack (e.g. create failed midway on disk-full): a plain
		// error makes Handle recreate the whole stack from spec, keeping
		// volumes. A degraded readiness error here would strand the app.
		return fmt.Errorf("service %s container missing", missing)
	}
	if firstErr == nil && (action == "start" || action == "restart") {
		// Readiness gate before reporting online (audit #13).
		for _, svc := range orderedServices(services(spec)) {
			if reason := m.waitServiceReady(ctx, spec, svc); reason != "" {
				return &degradedError{reason: reason}
			}
		}
	}
	return firstErr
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
			// Cap one console line well under the WS read limit
			// (audit #69): a container printing a huge single line
			// must not drop the agent connection.
			if len(line) > 64<<10 {
				line = line[:64<<10] + "…[truncated]"
			}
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
	// Panel-issued mTLS material (Phase 5); files above take precedence.
	TLSCAPEM   string
	TLSCertPEM string
	TLSKeyPEM  string
}

func wsURL(panelURL string) string {
	u := strings.TrimRight(panelURL, "/")
	u = strings.Replace(u, "https://", "wss://", 1)
	u = strings.Replace(u, "http://", "ws://", 1)
	return u + "/api/v1/agent/ws"
}

func (cfg Config) tlsConfig() (*tls.Config, error) {
	if cfg.TLSCAFile == "" && cfg.TLSCertFile == "" && cfg.TLSCertPEM == "" {
		return nil, nil
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.TLSCAFile != "" || cfg.TLSCAPEM != "" {
		caPEM := []byte(cfg.TLSCAPEM)
		if cfg.TLSCAFile != "" {
			data, err := os.ReadFile(cfg.TLSCAFile)
			if err != nil {
				return nil, err
			}
			caPEM = data
		}
		// Start from the system roots: the panel server certificate is
		// normally Let's Encrypt (Caddy), while the CA PEM issued with
		// the client certificate is the panel's AGENT CA. Replacing the
		// pool with the agent CA alone would fail verification of the
		// panel itself. The extra CA is added for panels serving TLS
		// directly with a private CA.
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("TLS CA: no certificates parsed")
		}
		tlsCfg.RootCAs = pool
	}
	switch {
	case cfg.TLSCertFile != "" && cfg.TLSKeyFile != "":
		cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			return nil, err
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	case cfg.TLSCertPEM != "" && cfg.TLSKeyPEM != "":
		cert, err := tls.X509KeyPair([]byte(cfg.TLSCertPEM), []byte(cfg.TLSKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("panel-issued client certificate: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}
	return tlsCfg, nil
}

// ErrUnauthorized is returned when the panel rejects the agent
// credential (rotated/revoked). Callers with a fresh join token should
// re-register instead of crash-looping.
var ErrUnauthorized = errors.New("panel rejected agent credential (401); re-join with a fresh join token")

var errUnauthorized = ErrUnauthorized

// Vars (not consts) so tests can shrink the timers.
var (
	// wsReadTimeout bounds silence from the panel: heartbeats/pings flow
	// every 15-30s, so 75s without a message or pong means the
	// connection is half-open (NAT/firewall idle drop) and must be
	// torn down and redialed instead of blocking forever (#49).
	wsReadTimeout  = 75 * time.Second
	wsPingInterval = 30 * time.Second
	// stableSession is how long a connection must survive before the
	// reconnect backoff resets to the minimum.
	stableSession = 60 * time.Second
)

// nextBackoff grows the reconnect delay after a failed/short session
// and resets it after a stable one (#49).
func nextBackoff(current, session time.Duration) time.Duration {
	if session >= stableSession {
		return time.Second
	}
	if current < 60*time.Second {
		return current * 2
	}
	return current
}

// Run connects to the panel and serves commands until ctx ends, reconnecting
// with exponential backoff + jitter. A 401 is fatal (dead credential).
func Run(ctx context.Context, cfg Config, logger *slog.Logger) error {
	backoff := time.Second
	for {
		started := time.Now()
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
		backoff = nextBackoff(backoff, time.Since(started))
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
	// emit writes one message; a write failure is fatal to the
	// connection (#49): closing the socket unblocks ReadJSON so Run
	// redials instead of heartbeating into a dead half-open socket.
	emit := func(msg Message) {
		writeMu.Lock()
		_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := ws.WriteJSON(msg)
		writeMu.Unlock()
		if err != nil {
			logger.Warn("channel write failed; closing connection to redial", "error", err)
			_ = ws.Close()
		}
	}
	extendRead := func() { _ = ws.SetReadDeadline(time.Now().Add(wsReadTimeout)) }
	extendRead()
	ws.SetPongHandler(func(string) error { extendRead(); return nil })
	ws.SetPingHandler(func(appData string) error {
		extendRead()
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return ws.WriteMessage(websocket.PongMessage, []byte(appData))
	})
	manager := NewManager(docker.New(cfg.DockerSocket), logger, emit)
	if err := docker.New(cfg.DockerSocket).Ping(ctx); err != nil {
		logger.Warn("docker daemon not reachable yet; server commands will fail until it is up",
			"socket", cfg.DockerSocket, "error", err)
	}

	info := sysinfo.Collect()
	helloMetrics := sysinfo.SampleMetrics()
	emit(Message{Type: "hello", AgentVersion: cfg.AgentVersion, OS: info.OS, Arch: info.Arch,
		Hostname: info.Hostname, Capacity: info.Capacity, Metrics: &helloMetrics})

	done := make(chan struct{})
	defer close(done)
	go func() { // heartbeat + ping + close on ctx cancel
		ticker := time.NewTicker(15 * time.Second)
		pingTicker := time.NewTicker(wsPingInterval)
		defer ticker.Stop()
		defer pingTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				_ = ws.Close()
				return
			case <-done:
				return
			case <-pingTicker.C:
				writeMu.Lock()
				_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				err := ws.WriteMessage(websocket.PingMessage, nil)
				writeMu.Unlock()
				if err != nil {
					logger.Warn("channel ping failed; closing connection to redial", "error", err)
					_ = ws.Close()
					return
				}
			case <-ticker.C:
				info := sysinfo.Collect()
				metrics := sysinfo.SampleMetrics()
				emit(Message{Type: "heartbeat", AgentVersion: cfg.AgentVersion, OS: info.OS, Arch: info.Arch,
					Hostname: info.Hostname, Capacity: info.Capacity,
					Metrics: &metrics, AppMetrics: manager.AppMetrics(ctx)})
			}
		}
	}()

	// 8 MiB read limit (audit #69), matching the panel. Large
	// payloads are chunked below this: file upload 768 KiB chunks
	// (backup download is agent->panel, also chunked); everything
	// else (specs, proxy routes, terminal input) is far smaller.
	ws.SetReadLimit(8 << 20)
	for {
		var cmd Command
		if err := ws.ReadJSON(&cmd); err != nil {
			return err
		}
		extendRead()
		if cmd.Type != "command" {
			continue
		}
		go manager.Handle(ctx, cmd)
	}
}
