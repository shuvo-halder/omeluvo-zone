// Command agent runs on a customer's own VPS (BYOS). On first start it
// exchanges a single-use join token for a node ID + agent credential,
// persists them to a state file, then heartbeats to the panel so restarts
// never need a new join token.
//
// Phase 1: after registration the agent holds an outbound WebSocket to the
// panel (heartbeat + commands) and manages Docker containers on this VPS.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/omeluvo-zone/agent/internal/channel"
	"github.com/omeluvo-zone/agent/internal/client"
	"github.com/omeluvo-zone/agent/internal/sysinfo"
)

// Version is the agent release reported to the panel. Release builds set
// it via -ldflags "-X main.Version=vX.Y.Z" (scripts/build-agent-release.sh).
var Version = "0.6.0-dev"

const defaultHeartbeatInterval = 15 * time.Second

// state is persisted after registration so restarts skip the join token.
type state struct {
	NodeID     string `json:"node_id"`
	AgentToken string `json:"agent_token"`
	PanelURL   string `json:"panel_url"`
	SavedAt    string `json:"saved_at"`
	// Panel-issued mTLS material (Phase 5); empty on token-only panels.
	CertPEM       string `json:"cert_pem,omitempty"`
	KeyPEM        string `json:"key_pem,omitempty"`
	CAPEM         string `json:"ca_pem,omitempty"`
	CertExpiresAt string `json:"cert_expires_at,omitempty"`
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("agent exited with error", "error", err)
		os.Exit(1)
	}
	logger.Info("agent stopped")
}

func run(logger *slog.Logger) error {
	panelFlag := flag.String("panel", "", "Panel base URL (or PANEL_URL env)")
	tokenFlag := flag.String("token", "", "Single-use join token (or JOIN_TOKEN env); only needed on first run")
	stateFlag := flag.String("state", "~/.omeluvo-zone/agent.json", "Path to the persisted agent state file")
	dockerFlag := flag.String("docker-socket", "", "Docker Engine unix socket (or DOCKER_SOCKET env; default /var/run/docker.sock)")
	tlsCAFlag := flag.String("tls-ca", "", "CA file to verify the panel TLS cert (or PANEL_TLS_CA env)")
	tlsCertFlag := flag.String("tls-cert", "", "Client certificate for mTLS (or PANEL_TLS_CERT env)")
	tlsKeyFlag := flag.String("tls-key", "", "Client key for mTLS (or PANEL_TLS_KEY env)")
	flag.Parse()

	statePath, err := expandHome(*stateFlag)
	if err != nil {
		return err
	}
	saved, _ := loadState(statePath) // missing/corrupt state => first run

	panelURL := firstNonEmpty(*panelFlag, os.Getenv("PANEL_URL"), saved.PanelURL, "http://localhost:8080")
	joinToken := firstNonEmpty(*tokenFlag, os.Getenv("JOIN_TOKEN"))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	api := client.New(panelURL)
	info := sysinfo.Collect()
	logger.Info("omeluvo-zone agent starting",
		"version", Version, "panel", panelURL,
		"hostname", info.Hostname, "os", info.OS, "arch", info.Arch,
		"cpu_cores", info.Capacity.CPUCores, "memory_mb", info.Capacity.MemoryMB, "disk_mb", info.Capacity.DiskMB)

	heartbeatInterval := defaultHeartbeatInterval
	if saved.NodeID != "" && saved.AgentToken != "" {
		logger.Info("using saved agent credential", "node_id", saved.NodeID, "state", statePath)
	} else {
		if joinToken == "" {
			return fmt.Errorf("no saved credential at %s and no join token given (--token or JOIN_TOKEN)", statePath)
		}
		resp, err := api.Register(ctx, client.RegisterRequest{
			JoinToken:    joinToken,
			Hostname:     info.Hostname,
			OS:           info.OS,
			Arch:         info.Arch,
			AgentVersion: Version,
			Capacity:     info.Capacity,
		})
		if err != nil {
			return fmt.Errorf("register with panel: %w", err)
		}
		saved = state{
			NodeID:     resp.NodeID,
			AgentToken: resp.AgentToken,
			PanelURL:   panelURL,
			SavedAt:    time.Now().UTC().Format(time.RFC3339),
		}
		if resp.MTLS != nil {
			saved.CertPEM = resp.MTLS.CertPEM
			saved.KeyPEM = resp.MTLS.KeyPEM
			saved.CAPEM = resp.MTLS.CAPEM
			saved.CertExpiresAt = resp.MTLS.ExpiresAt
			logger.Info("panel issued mTLS client certificate", "expires_at", resp.MTLS.ExpiresAt)
		}
		if err := saveState(statePath, saved); err != nil {
			return fmt.Errorf("save agent state: %w", err)
		}
		if resp.HeartbeatIntervalSeconds > 0 {
			heartbeatInterval = time.Duration(resp.HeartbeatIntervalSeconds) * time.Second
		}
		logger.Info("registered with panel", "node_id", saved.NodeID, "heartbeat_interval", heartbeatInterval.String())
	}

	// Rotate the client certificate when it is missing or expiring soon.
	// Failure is non-fatal: the bearer token still authenticates.
	if saved.CertPEM == "" || certExpiringSoon(saved.CertExpiresAt) {
		if rotated, err := api.RotateCert(ctx, saved.AgentToken); err == nil && rotated.MTLS != nil {
			saved.CertPEM = rotated.MTLS.CertPEM
			saved.KeyPEM = rotated.MTLS.KeyPEM
			saved.CAPEM = rotated.MTLS.CAPEM
			saved.CertExpiresAt = rotated.MTLS.ExpiresAt
			if err := saveState(statePath, saved); err != nil {
				logger.Warn("save rotated certificate state", "error", err)
			} else {
				logger.Info("rotated mTLS client certificate", "expires_at", rotated.MTLS.ExpiresAt)
			}
		} else if err != nil {
			logger.Info("certificate rotation not available (token-only panel?)", "error", err)
		}
	}

	_ = heartbeatInterval // heartbeat now rides the WebSocket channel
	dockerSocket := firstNonEmpty(*dockerFlag, os.Getenv("DOCKER_SOCKET"), "/var/run/docker.sock")
	logger.Info("starting panel channel", "docker_socket", dockerSocket)
	return channel.Run(ctx, channel.Config{
		PanelURL:     panelURL,
		AgentToken:   saved.AgentToken,
		AgentVersion: Version,
		DockerSocket: dockerSocket,
		TLSCAFile:    firstNonEmpty(*tlsCAFlag, os.Getenv("PANEL_TLS_CA")),
		TLSCertFile:  firstNonEmpty(*tlsCertFlag, os.Getenv("PANEL_TLS_CERT")),
		TLSKeyFile:   firstNonEmpty(*tlsKeyFlag, os.Getenv("PANEL_TLS_KEY")),
		TLSCAPEM:     saved.CAPEM,
		TLSCertPEM:   saved.CertPEM,
		TLSKeyPEM:    saved.KeyPEM,
	}, logger)
}

func loadState(path string) (state, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return state{}, err
	}
	var s state
	if err := json.Unmarshal(data, &s); err != nil {
		return state{}, err
	}
	return s, nil
}

// saveState writes the credential file with owner-only permissions.
func saveState(path string, s state) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		return filepath.Join(home, strings.TrimPrefix(path, "~/")), nil
	}
	return path, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// certExpiringSoon reports whether the stored certificate expires within
// 30 days (or its expiry is unparseable).
func certExpiringSoon(expiresAt string) bool {
	if expiresAt == "" {
		return true
	}
	exp, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		return true
	}
	return time.Until(exp) < 30*24*time.Hour
}
