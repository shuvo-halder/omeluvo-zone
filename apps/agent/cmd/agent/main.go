// Command agent runs on a customer's own VPS (BYOS). On first start it
// exchanges a single-use join token for a node ID + agent credential,
// persists them to a state file, then heartbeats to the panel so restarts
// never need a new join token.
//
// Phase 1 TODO: manage game servers via Docker (create/start/stop/console)
// on instructions received from the panel.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/omeluvo-zone/agent/internal/client"
	"github.com/omeluvo-zone/agent/internal/sysinfo"
)

// Version is the agent release reported to the panel.
const Version = "0.1.0"

const defaultHeartbeatInterval = 15 * time.Second

// state is persisted after registration so restarts skip the join token.
type state struct {
	NodeID     string `json:"node_id"`
	AgentToken string `json:"agent_token"`
	PanelURL   string `json:"panel_url"`
	SavedAt    string `json:"saved_at"`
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
		if err := saveState(statePath, saved); err != nil {
			return fmt.Errorf("save agent state: %w", err)
		}
		if resp.HeartbeatIntervalSeconds > 0 {
			heartbeatInterval = time.Duration(resp.HeartbeatIntervalSeconds) * time.Second
		}
		logger.Info("registered with panel", "node_id", saved.NodeID, "heartbeat_interval", heartbeatInterval.String())
	}

	return heartbeatLoop(ctx, logger, api, saved.AgentToken, heartbeatInterval)
}

// heartbeatLoop sends an immediate heartbeat, then one per interval until
// the context is cancelled. Transient failures are logged and retried on
// the next tick; a 401 means the credential is dead and needs a re-join.
func heartbeatLoop(ctx context.Context, logger *slog.Logger, api *client.Client, agentToken string, interval time.Duration) error {
	send := func() error {
		info := sysinfo.Collect()
		resp, err := api.Heartbeat(ctx, agentToken, client.HeartbeatRequest{
			AgentVersion: Version,
			Capacity:     info.Capacity,
		})
		if err != nil {
			var httpErr *client.HTTPError
			if errors.As(err, &httpErr) && httpErr.StatusCode == 401 {
				return fmt.Errorf("agent credential rejected by panel (401); delete the state file and re-join with a new token: %w", err)
			}
			logger.Warn("heartbeat failed, will retry", "error", err)
			return nil
		}
		logger.Info("heartbeat ok", "server_time", resp.ServerTime)
		return nil
	}

	if err := send(); err != nil {
		return err
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			logger.Info("shutdown signal received")
			return nil
		case <-ticker.C:
			if err := send(); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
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
