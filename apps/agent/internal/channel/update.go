package channel

// Agent self-update: the panel sends action "agent_update" with
// {version, download_url, sha256}. The agent downloads the new binary
// next to the running executable, verifies the SHA-256 (fail closed:
// no checksum or a mismatch leaves the current binary untouched),
// atomically renames it into place keeping the old binary as
// "<exe>.bak", then exits so systemd (Restart=always) starts the new
// binary. Progress is reported as agent_update_status events with
// Status downloading|verifying|restarting|error.
//
// Rollback is manual: stop the service, mv zone-agent.bak zone-agent,
// start it. The .bak is only replaced on the next successful update.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// maxAgentBinaryBytes caps the download (release binaries are ~15 MB).
const maxAgentBinaryBytes = 256 << 20

type agentUpdatePayload struct {
	Version     string `json:"version"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256"`
}

func (m *Manager) updateStatus(cmd Command, status string, err error) {
	msg := Message{Type: "event", Event: "agent_update_status",
		CommandID: cmd.CommandID, Status: status, OK: boolPtr(err == nil)}
	if err != nil {
		msg.Error = err.Error()
		m.logger.Error("agent update failed", "error", err)
	}
	m.emit(msg)
}

// handleAgentUpdate runs one self-update. Concurrent updates are
// refused; the process exits on success (via m.updateRestart).
func (m *Manager) handleAgentUpdate(ctx context.Context, cmd Command) {
	if !m.updateMu.TryLock() {
		m.updateStatus(cmd, "error", fmt.Errorf("an agent update is already in progress"))
		return
	}
	defer m.updateMu.Unlock()

	var p agentUpdatePayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		m.updateStatus(cmd, "error", fmt.Errorf("invalid update payload: %w", err))
		return
	}
	if err := m.runAgentUpdate(ctx, cmd, p); err != nil {
		m.updateStatus(cmd, "error", err)
		return
	}
	// runAgentUpdate emitted "restarting" and invoked the restart hook;
	// in production that hook exits the process.
}

func (m *Manager) runAgentUpdate(ctx context.Context, cmd Command, p agentUpdatePayload) error {
	wantSHA := strings.ToLower(strings.TrimSpace(p.SHA256))
	if len(wantSHA) != 64 {
		return fmt.Errorf("sha256 checksum is required (64 hex chars); refusing unverified update")
	}
	if _, err := hex.DecodeString(wantSHA); err != nil {
		return fmt.Errorf("sha256 checksum is not valid hex")
	}
	if err := validateUpdateURL(p.DownloadURL); err != nil {
		return err
	}

	exePath := m.updateExePath
	if exePath == nil {
		exePath = defaultExePath
	}
	exe, err := exePath()
	if err != nil {
		return fmt.Errorf("locate agent binary: %w", err)
	}
	dir := filepath.Dir(exe)

	m.logger.Info("agent update starting", "version", p.Version, "url", p.DownloadURL)
	m.updateStatus(cmd, "downloading", nil)

	client := m.updateHTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	// #80: redirects must not downgrade to http or jump to a private
	// address after the initial URL was validated.
	guarded := *client
	prevRedirect := client.CheckRedirect
	guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		if err := validateUpdateURL(req.URL.String()); err != nil {
			return err
		}
		if prevRedirect != nil {
			return prevRedirect(req, via)
		}
		return nil
	}
	client = &guarded
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.DownloadURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "omeluvo-zone-agent")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download agent binary: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download agent binary: HTTP %d (release published yet?)", resp.StatusCode)
	}
	if resp.ContentLength > maxAgentBinaryBytes {
		return fmt.Errorf("agent binary too large: %d bytes", resp.ContentLength)
	}

	tmp, err := os.CreateTemp(dir, ".zone-agent-update-*")
	if err != nil {
		return fmt.Errorf("create temp binary in %s: %w (systemd ProtectSystem may make it read-only; add the bin dir to ReadWritePaths)", dir, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after successful rename

	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(resp.Body, maxAgentBinaryBytes+1))
	if err != nil {
		tmp.Close()
		return fmt.Errorf("download agent binary: %w", err)
	}
	if written > maxAgentBinaryBytes {
		tmp.Close()
		return fmt.Errorf("agent binary too large: over %d bytes", maxAgentBinaryBytes)
	}
	if written == 0 {
		tmp.Close()
		return fmt.Errorf("downloaded agent binary is empty")
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	m.updateStatus(cmd, "verifying", nil)
	gotSHA := hex.EncodeToString(hash.Sum(nil))
	if gotSHA != wantSHA {
		return fmt.Errorf("checksum mismatch: got %s, want %s; current binary untouched", gotSHA, wantSHA)
	}

	// Swap: current -> .bak, new -> current. Renaming the running
	// binary is safe on Linux; the process keeps its inode.
	bak := exe + ".bak"
	_ = os.Remove(bak)
	if err := os.Rename(exe, bak); err != nil {
		return fmt.Errorf("back up current binary: %w", err)
	}
	if err := os.Rename(tmpName, exe); err != nil {
		_ = os.Rename(bak, exe) // roll back
		return fmt.Errorf("install new binary (rolled back): %w", err)
	}
	// SELinux (RHEL family): relabel so systemd can exec the new file.
	if path, err := exec.LookPath("restorecon"); err == nil {
		_ = exec.Command(path, exe).Run()
	}
	m.logger.Info("agent update installed; restarting", "version", p.Version, "backup", bak)
	m.updateStatus(cmd, "restarting", nil)

	restart := m.updateRestart
	if restart == nil {
		restart = func() {
			// Give the status event a moment to flush, then exit;
			// systemd Restart=always starts the new binary.
			time.Sleep(500 * time.Millisecond)
			os.Exit(0)
		}
	}
	restart()
	return nil
}

func defaultExePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

// validateUpdateURL requires https, except http to a loopback host
// (local test mirrors). The checksum is the real integrity gate; this
// stops a compromised panel message from pointing the agent at plain
// http on the open internet.
func validateUpdateURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return fmt.Errorf("download_url is not a valid URL")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "localhost" {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return fmt.Errorf("download_url must be https (http allowed only for loopback)")
	default:
		return fmt.Errorf("download_url must be https")
	}
}
