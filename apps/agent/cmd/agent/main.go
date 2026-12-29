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
	"crypto/sha256"
	"encoding/hex"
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
	// JoinTokenHash is the SHA-256 of the join token that produced this
	// credential. The installer persists JOIN_TOKEN in agent.env, so on
	// restart the same (already consumed) token is presented again and
	// must be ignored; a *different* token means the operator explicitly
	// re-joined (e.g. after token rotation/revocation bricked the old
	// credential) and must re-register, replacing this state.
	JoinTokenHash string `json:"join_token_hash,omitempty"`
}

// joinTokenHash fingerprints a join token without storing it.
func joinTokenHash(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// shouldRegister decides between the saved credential and a presented
// join token. A presented token that differs from the one recorded in
// the state wins (#48: rotate/revoke recovery). Legacy state without a
// recorded hash must ignore the presented token: it is almost certainly
// the stale, already-consumed JOIN_TOKEN persisted in agent.env, and
// re-registering with it crash-loops the node. An explicit re-join goes
// through the installer, which clears the state file on --token re-run,
// so no saved credential remains to protect in that path.
func shouldRegister(saved state, joinToken string) bool {
	if saved.NodeID == "" || saved.AgentToken == "" {
		return true
	}
	return joinToken != "" && saved.JoinTokenHash != "" && joinTokenHash(joinToken) != saved.JoinTokenHash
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

	if err := client.ValidatePanelURL(panelURL); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	api := client.New(panelURL)
	info := sysinfo.Collect()
	logger.Info("omeluvo-zone agent starting",
		"version", Version, "panel", panelURL,
		"hostname", info.Hostname, "os", info.OS, "arch", info.Arch,
		"cpu_cores", info.Capacity.CPUCores, "memory_mb", info.Capacity.MemoryMB, "disk_mb", info.Capacity.DiskMB)

	// #70: warn on an unsynchronized clock — TLS verification and
	// join-token expiry both fail mysteriously under clock skew.
	if synced, known := sysinfo.ClockSynchronized(); known && !synced {
		logger.Warn("system clock is not NTP-synchronized; TLS and join-token expiry may fail — enable NTP (timedatectl set-ntp true) and check the clock")
	}

	heartbeatInterval := defaultHeartbeatInterval
	register := func() error {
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
			NodeID:        resp.NodeID,
			AgentToken:    resp.AgentToken,
			PanelURL:      panelURL,
			SavedAt:       time.Now().UTC().Format(time.RFC3339),
			JoinTokenHash: joinTokenHash(joinToken),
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
		// #70: the join token is consumed; scrub it from agent.env so a
		// single-use secret does not sit on disk for the node's lifetime.
		scrubJoinTokenFromEnvFile(logger, joinToken)
		// #78: also drop it from this process's environment so child
		// processes (git, docker build, host exec) cannot inherit it
		// via /proc/<pid>/environ or env dumps. The local variable is
		// kept only as the consumed-token hash reference for the
		// unauthorized-recovery check.
		_ = os.Unsetenv("JOIN_TOKEN")
		return nil
	}
	if shouldRegister(saved, joinToken) {
		if saved.NodeID != "" {
			logger.Info("explicit join token presented; re-registering and replacing saved credential", "old_node_id", saved.NodeID)
		}
		if err := register(); err != nil {
			return err
		}
	} else {
		logger.Info("using saved agent credential", "node_id", saved.NodeID, "state", statePath)
		// Upgrade path (#70): installs from before token scrubbing
		// still carry the consumed JOIN_TOKEN in agent.env; clear it
		// when it provably is the consumed one (hash match). Legacy
		// state without a hash cannot prove that, so the installer
		// clears those on re-run instead of risking a fresh token.
		if joinToken != "" && saved.JoinTokenHash == joinTokenHash(joinToken) {
			scrubJoinTokenFromEnvFile(logger, joinToken)
			_ = os.Unsetenv("JOIN_TOKEN") // consumed token: not for children (#78)
		}
	}

	_ = heartbeatInterval // heartbeat now rides the WebSocket channel
	dockerSocket := firstNonEmpty(*dockerFlag, os.Getenv("DOCKER_SOCKET"), "/var/run/docker.sock")
	for {
		logger.Info("starting panel channel", "docker_socket", dockerSocket)
		// #63: rotate the mTLS cert before expiry during runtime (not
		// only at process start): hourly check, rotate via REST with
		// the current identity, save, and reconnect on the new cert.
		chanCtx, cancelChan := context.WithCancel(ctx)
		rotated := make(chan struct{}, 1)
		go watchCertRotation(chanCtx, logger, panelURL, statePath, &saved,
			firstNonEmpty(*tlsCAFlag, os.Getenv("PANEL_TLS_CA")),
			firstNonEmpty(*tlsCertFlag, os.Getenv("PANEL_TLS_CERT")),
			firstNonEmpty(*tlsKeyFlag, os.Getenv("PANEL_TLS_KEY")),
			func() {
				select {
				case rotated <- struct{}{}:
				default:
				}
				cancelChan()
			})
		err := channel.Run(chanCtx, channel.Config{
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
		cancelChan()
		select {
		case <-rotated:
			logger.Info("reconnecting with rotated mTLS certificate")
			continue
		default:
		}
		if err == nil || ctx.Err() != nil {
			return err
		}
		// Credential rotated/revoked panel-side: with a fresh join token
		// available, re-register instead of crash-looping (#48). The
		// consumed-token hash check prevents looping on a spent token.
		if errors.Is(err, channel.ErrUnauthorized) && shouldRegister(saved, joinToken) {
			logger.Warn("panel rejected saved credential; re-registering with presented join token")
			if rerr := register(); rerr != nil {
				return rerr
			}
			continue
		}
		return err
	}
}

// agentEnvPath is the systemd EnvironmentFile the installer writes.
// OZ_AGENT_ENV overrides it (tests, non-standard installs).
func agentEnvPath() string {
	if v := os.Getenv("OZ_AGENT_ENV"); v != "" {
		return v
	}
	return "/etc/omeluvo-zone/agent.env"
}

// scrubJoinTokenFromEnvFile blanks the JOIN_TOKEN line in agent.env
// after the token has been consumed (#70). Only a line whose value
// matches the consumed token is touched, so a different (fresh) token
// an operator just wrote there is never erased. Best effort: failures
// are logged, never fatal — the credential is already saved.
func scrubJoinTokenFromEnvFile(logger *slog.Logger, consumed string) {
	if consumed == "" {
		return
	}
	path := agentEnvPath()
	body, err := os.ReadFile(path)
	if err != nil {
		return // no env file (flag/dev runs): nothing to scrub
	}
	lines := strings.Split(string(body), "\n")
	changed := false
	for i, line := range lines {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && key == "JOIN_TOKEN" && strings.TrimSpace(value) == consumed {
			lines[i] = "JOIN_TOKEN="
			changed = true
		}
	}
	if !changed {
		return
	}
	// Atomic replace in the same directory, owner-only like the original.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agent.env-*")
	if err != nil {
		logger.Warn("could not scrub join token from agent.env", "path", path, "error", err)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		logger.Warn("could not scrub join token from agent.env", "path", path, "error", err)
		return
	}
	if _, err := tmp.WriteString(strings.Join(lines, "\n")); err != nil {
		tmp.Close()
		logger.Warn("could not scrub join token from agent.env", "path", path, "error", err)
		return
	}
	if err := tmp.Close(); err != nil {
		logger.Warn("could not scrub join token from agent.env", "path", path, "error", err)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		logger.Warn("could not scrub join token from agent.env", "path", path, "error", err)
		return
	}
	logger.Info("cleared consumed join token from agent.env", "path", path)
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

// watchCertRotation checks hourly (and immediately) whether the stored
// cert expires within 30 days; if so it rotates via the panel REST API
// using the current mTLS identity, persists the new material into
// *saved + the state file, and calls onRotated to force a reconnect.
func watchCertRotation(ctx context.Context, logger *slog.Logger, panelURL, statePath string, saved *state, caFile, certFile, keyFile string, onRotated func()) {
	check := func() bool {
		if saved.CertPEM == "" || !certExpiringSoon(saved.CertExpiresAt) {
			return false
		}
		api, err := client.NewWithTLS(panelURL, client.TLSMaterial{
			CAFile: caFile, CertFile: certFile, KeyFile: keyFile,
			CAPEM: saved.CAPEM, CertPEM: saved.CertPEM, KeyPEM: saved.KeyPEM,
		})
		if err != nil {
			logger.Warn("cert rotation: TLS client", "error", err)
			return false
		}
		resp, err := api.RotateCert(ctx, saved.AgentToken)
		if err != nil || resp.MTLS == nil {
			logger.Warn("cert rotation failed; will retry", "error", err)
			return false
		}
		saved.CertPEM = resp.MTLS.CertPEM
		saved.KeyPEM = resp.MTLS.KeyPEM
		saved.CAPEM = resp.MTLS.CAPEM
		saved.CertExpiresAt = resp.MTLS.ExpiresAt
		if err := saveState(statePath, *saved); err != nil {
			logger.Warn("cert rotation: save state", "error", err)
			return false
		}
		logger.Info("rotated mTLS client certificate", "expires_at", resp.MTLS.ExpiresAt)
		return true
	}
	if check() {
		onRotated()
		return
	}
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if check() {
				onRotated()
				return
			}
		}
	}
}
