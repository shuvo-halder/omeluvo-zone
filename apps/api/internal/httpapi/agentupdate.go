package httpapi

// Agent auto-update triggers.
//
//	POST /api/v1/vps/{id}/agent-update        node owner / team admin
//	POST /api/v1/nodes/{id}/agent-update      alias
//	POST /api/v1/admin/nodes/{id}/agent-update  platform admin, any node
//
// Body (all optional): {"version":"v0.7.0","download_url":"https://…",
// "sha256":"<64 hex>"}. Defaults: version = AGENT_LATEST_VERSION,
// download_url = <AGENT_RELEASE_BASE_URL>/<version>/zone-agent-linux-<arch>
// (GitHub Releases of shuvo-halder/omeluvo-zone), sha256 fetched from
// the release's sha256sums.txt. The agent refuses unverified binaries,
// so a missing release/checksum fails here with a clear error instead
// of sending a doomed command. Progress arrives as agent_update_status
// events (logged + audited in hub.go); the node reconnects on the new
// version and heartbeat updates agent_version.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/store"
)

var (
	agentVersionRe = regexp.MustCompile(`^v?\d+\.\d+\.\d+([-.+][0-9A-Za-z.-]+)?$`)
	sha256HexRe    = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// normalizeAgentVersion returns the release-tag form ("v0.7.0").
func normalizeAgentVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return v
}

// agentUpdateAvailable reports whether latest is newer than current.
// Unparseable versions fall back to plain inequality; empty latest
// (AGENT_LATEST_VERSION unset) means "unknown", never an update nag.
func agentUpdateAvailable(current, latest string) bool {
	latest = normalizeAgentVersion(latest)
	if latest == "" {
		return false
	}
	current = normalizeAgentVersion(current)
	if current == "" {
		return true
	}
	c, cok := parseSemver(current)
	l, lok := parseSemver(latest)
	if cok && lok {
		for i := 0; i < 3; i++ {
			if l[i] != c[i] {
				return l[i] > c[i]
			}
		}
		return false
	}
	return current != latest
}

func parseSemver(v string) ([3]int, bool) {
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// nodeJSONFor is toNodeJSON plus update availability from config.
func (s *Server) nodeJSONFor(n store.Node) nodeJSON {
	out := toNodeJSON(n)
	out.LatestAgentVersion = normalizeAgentVersion(s.cfg.AgentLatestVersion)
	out.AgentUpdateAvailable = agentUpdateAvailable(n.AgentVersion, s.cfg.AgentLatestVersion)
	return out
}

type agentUpdateRequest struct {
	Version     string `json:"version"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256"`
}

// handleNodeAgentUpdate: POST /api/v1/vps/{id}/agent-update (owner/admin).
func (s *Server) handleNodeAgentUpdate(w http.ResponseWriter, r *http.Request) {
	user, node, _, ok := s.accessibleNode(w, r, store.TeamRoleAdmin)
	if !ok {
		return
	}
	s.dispatchAgentUpdate(w, r, user, node, false)
}

// handleAdminNodeAgentUpdate: POST /api/v1/admin/nodes/{id}/agent-update.
func (s *Server) handleAdminNodeAgentUpdate(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	node, found := s.store.NodeByID(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return
	}
	s.dispatchAgentUpdate(w, r, user, node, true)
}

// dispatchAgentUpdate: platformAdmin may pass a custom download_url /
// sha256; owners and team admins (#56) may only trigger the panel's
// configured release — a custom URL is an arbitrary root binary on the
// VPS, bypassing the host-tools opt-in.
func (s *Server) dispatchAgentUpdate(w http.ResponseWriter, r *http.Request, actor store.User, node store.Node, platformAdmin bool) {
	var req agentUpdateRequest
	if r.ContentLength != 0 && !decodeJSON(w, r, &req) {
		return
	}
	if !platformAdmin && (strings.TrimSpace(req.DownloadURL) != "" || strings.TrimSpace(req.SHA256) != "") {
		writeError(w, http.StatusForbidden, "custom_update_forbidden",
			"Custom download_url/sha256 is restricted to platform admins. Trigger the update without them to use the configured release.")
		return
	}
	version := normalizeAgentVersion(req.Version)
	if version == "" {
		version = normalizeAgentVersion(s.cfg.AgentLatestVersion)
	}
	if !platformAdmin && version != "" && node.AgentVersion != "" &&
		!agentUpdateAvailable(node.AgentVersion, version) &&
		normalizeAgentVersion(node.AgentVersion) != version {
		// #80: owners/team admins may only move forward; rollback to an
		// older (possibly vulnerable) agent is a platform-admin action.
		writeError(w, http.StatusForbidden, "agent_downgrade_forbidden",
			"Downgrading the agent is restricted to platform admins.")
		return
	}
	if version != "" && !agentVersionRe.MatchString(version) {
		writeError(w, http.StatusBadRequest, "validation_error", "version must look like v1.2.3.")
		return
	}
	arch := strings.TrimSpace(node.Arch)
	if arch == "" {
		arch = "amd64"
	}
	if arch != "amd64" && arch != "arm64" {
		writeError(w, http.StatusBadRequest, "validation_error",
			fmt.Sprintf("No agent release asset for arch %q (amd64/arm64 only).", arch))
		return
	}
	asset := "zone-agent-linux-" + arch
	downloadURL := strings.TrimSpace(req.DownloadURL)
	if downloadURL == "" {
		if version == "" {
			writeError(w, http.StatusBadRequest, "validation_error",
				"No version given and AGENT_LATEST_VERSION is not set on the panel.")
			return
		}
		downloadURL = strings.TrimRight(s.cfg.AgentReleaseBaseURL, "/") + "/" + version + "/" + asset
	}
	if !validAgentDownloadURL(downloadURL) {
		writeError(w, http.StatusBadRequest, "validation_error",
			"download_url must be https (http allowed only for loopback mirrors).")
		return
	}
	sha := strings.ToLower(strings.TrimSpace(req.SHA256))
	if sha == "" {
		// Derive from the release checksum file next to the asset.
		sumsURL := downloadURL[:strings.LastIndex(downloadURL, "/")+1] + "sha256sums.txt"
		fetched, err := fetchReleaseChecksum(r.Context(), sumsURL, asset, !s.cfg.IsProduction())
		if err != nil {
			s.internalError(w, http.StatusBadGateway, "release_unavailable",
				"Could not fetch the release checksum. Is the release published? Pass sha256 explicitly to override.", err)
			return
		}
		sha = fetched
	}
	if !sha256HexRe.MatchString(sha) {
		writeError(w, http.StatusBadRequest, "validation_error", "sha256 must be 64 hex characters.")
		return
	}
	if !s.hub.AgentOnline(node.ID) {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return
	}
	payload := map[string]any{"version": version, "download_url": downloadURL, "sha256": sha}
	raw, _ := json.Marshal(payload)
	if !s.hub.SendCommand(node.ID, AgentCommand{Action: "agent_update", Payload: raw}) {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return
	}
	s.audit(actor.ID, "agent.update_requested",
		fmt.Sprintf("node=%s version=%s url=%s", node.ID, version, downloadURL))
	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok": true, "node_id": node.ID, "version": version,
		"download_url": downloadURL, "current_agent_version": node.AgentVersion,
		"message": "Update sent to the agent; it will download, verify, restart, and reconnect on the new version.",
	})
}

// validAgentDownloadURL mirrors the agent-side rule: https anywhere,
// http only to loopback (local release mirrors / tests).
func validAgentDownloadURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// fetchReleaseChecksum reads a sha256sums.txt ("<hex>  <asset>" lines)
// and returns the checksum for asset. SSRF-guarded (#56): https only
// (http loopback only when allowLoopback, i.e. non-production dev
// mirrors/tests), every resolved IP must be public (checked again at
// dial time against DNS rebinding), redirects capped and re-validated
// per hop so a public URL cannot bounce the panel into private space.
func fetchReleaseChecksum(ctx context.Context, sumsURL, asset string, allowLoopback bool) (string, error) {
	if err := validateChecksumURL(sumsURL, allowLoopback); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := &http.Client{
		Transport: &http.Transport{
			DialContext:         strictGuardedDialContext(allowLoopback),
			TLSHandshakeTimeout: 5 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			return validateChecksumURL(req.URL.String(), allowLoopback)
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sumsURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: HTTP %d", sumsURL, resp.StatusCode)
	}
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 1<<20))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == asset &&
			sha256HexRe.MatchString(fields[0]) {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("no checksum for %s in %s", asset, sumsURL)
}

func validateChecksumURL(raw string, allowLoopback bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid checksum URL")
	}
	if u.User != nil {
		return fmt.Errorf("checksum URL must not contain credentials")
	}
	host := u.Hostname()
	if u.Scheme == "http" {
		if allowLoopback && isLoopbackHost(host) {
			return nil
		}
		return fmt.Errorf("checksum URL must use https")
	}
	if u.Scheme != "https" {
		return fmt.Errorf("checksum URL must use https")
	}
	if isLoopbackHost(host) {
		if allowLoopback {
			return nil
		}
		return fmt.Errorf("checksum host must be public")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return fmt.Errorf("checksum host must be a public IP address")
		}
		return nil
	}
	ips, err := lookupIP(host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("checksum host does not resolve")
	}
	for _, ip := range ips {
		if !isPublicIP(ip) {
			return fmt.Errorf("checksum host resolves to a non-public address")
		}
	}
	return nil
}
