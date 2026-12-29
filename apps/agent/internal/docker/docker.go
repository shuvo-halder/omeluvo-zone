// Package docker is a minimal Docker Engine API client over the unix
// socket (no shelling out to the docker CLI). It implements exactly what
// the agent needs: image pull, container create/start/stop/restart/kill/
// remove/inspect, log streaming, stdin attach and one-shot stats.
//
// Isolation defaults for every container: CapDrop ALL with only the caps
// common entrypoints need to chown data volumes, drop to an unprivileged
// user and bind low ports (CHOWN, DAC_OVERRIDE, SETUID, SETGID,
// NET_BIND_SERVICE), no-new-privileges, pids limit, memory + CPU limits,
// log rotation. Images that start as root drop privileges themselves;
// User is not forced (documented in docs/PHASE2.md).
package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// VolumeBind is a named volume mounted into a container.
type VolumeBind struct {
	Volume string // full Docker volume name
	Mount  string
}

// PortBind publishes one container port on the host.
type PortBind struct {
	HostIP        string // "" = 0.0.0.0
	HostPort      int
	ContainerPort int
	Protocol      string
}

// Spec describes one container to create (one service of an app stack, or
// the Caddy reverse proxy).
type Spec struct {
	ServerID string // app id (labels/naming); "" for the proxy
	Name     string
	// ContainerName overrides the deterministic oz-<id> name.
	ContainerName string
	Image         string
	Env           map[string]string
	Command       []string
	MemoryMB      int
	CPULimit      int // percent of one core
	// Port is the host port for ContainerPort (0 = not published).
	Port          int
	ContainerPort int
	Protocol      string
	// ExtraPorts publishes additional ports (proxy 80/443/2019).
	ExtraPorts []PortBind
	// Volumes defaults to oz-<id>-data:/data when empty.
	Volumes []VolumeBind
	// Network is the app network; Alias is this container's DNS name on it.
	Network string
	Alias   string
	// ProxyNetwork, when set, also attaches the container there with
	// ProxyAlias (main services, so Caddy can reach them).
	ProxyNetwork string
	ProxyAlias   string
	Labels       map[string]string
}

// Stats is a parsed one-shot container stats snapshot.
type Stats struct {
	CPUPercent float64
	MemoryMB   float64
	MemoryPct  float64
	NetRxMB    float64
	NetTxMB    float64
}

// Client talks to the Docker Engine API on a unix socket.
type Client struct {
	socketPath string
	http       *http.Client
}

// New returns a Client for the given socket path (default
// /var/run/docker.sock when empty).
func New(socketPath string) *Client {
	if socketPath == "" {
		socketPath = "/var/run/docker.sock"
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
	}
	return &Client{socketPath: socketPath, http: &http.Client{Transport: transport}}
}

// ContainerName is the deterministic Docker name for a server.
func ContainerName(serverID string) string {
	short := strings.ReplaceAll(serverID, "-", "")
	if len(short) > 16 {
		short = short[:16]
	}
	return "oz-" + short
}

// VolumeName is the deterministic data volume for a server.
func VolumeName(serverID string) string { return ContainerName(serverID) + "-data" }

func (c *Client) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.http.Do(req)
}

func check(resp *http.Response, want ...int) error {
	for _, code := range want {
		if resp.StatusCode == code {
			return nil
		}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("docker API %s: %s", resp.Status, strings.TrimSpace(string(body)))
}

// Ping verifies the daemon is reachable.
func (c *Client) Ping(ctx context.Context) error {
	resp, err := c.do(ctx, http.MethodGet, "/_ping", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return check(resp, http.StatusOK)
}

// imagePresent reports whether the image exists in the local store.
func (c *Client) imagePresent(ctx context.Context, image string) bool {
	resp, err := c.do(ctx, http.MethodGet, "/images/"+url.PathEscape(image)+"/json", nil)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

// EnsureImage pulls the image when it is not present locally.
func (c *Client) EnsureImage(ctx context.Context, image string) error {
	if c.imagePresent(ctx, image) {
		return nil
	}
	return c.pullImage(ctx, image)
}

// PullImage implements pull policy "always" for deploy/redeploy (#70):
// a mutable tag (wordpress:latest) must pick up the new digest instead
// of silently reusing the stale local copy. Two exceptions keep deploys
// working: locally built git-deploy images (oz-git-*) exist only on
// this host, and when the registry is unreachable but a local copy
// exists the deploy proceeds on the local copy rather than failing.
func (c *Client) PullImage(ctx context.Context, image string) error {
	if strings.HasPrefix(image, "oz-git-") {
		return c.EnsureImage(ctx, image)
	}
	if err := c.pullImage(ctx, image); err != nil {
		if c.imagePresent(ctx, image) {
			return nil // registry down: fall back to the local copy
		}
		return err
	}
	return nil
}

// pullImage unconditionally pulls the image from its registry.
func (c *Client) pullImage(ctx context.Context, image string) error {
	name, tag := image, "latest"
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		name, tag = image[:i], image[i+1:]
	}
	q := url.Values{"fromImage": {name}, "tag": {tag}}
	resp, err := c.do(ctx, http.MethodPost, "/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusOK); err != nil {
		return err
	}
	// Drain the pull progress stream; surface embedded errors.
	dec := json.NewDecoder(resp.Body)
	for {
		var entry struct {
			Error string `json:"error"`
		}
		if err := dec.Decode(&entry); err != nil {
			break
		}
		if entry.Error != "" {
			return fmt.Errorf("pull %s: %s", image, entry.Error)
		}
	}
	return nil
}

// CreatePayload builds the container-create request body (exported for tests).
func CreatePayload(spec Spec) map[string]any {
	protocol := spec.Protocol
	if protocol == "" {
		protocol = "tcp"
	}
	env := make(map[string]string, len(spec.Env))
	for k, v := range spec.Env {
		env[k] = v
	}
	envList := make([]string, 0, len(env))
	for k, v := range env {
		envList = append(envList, k+"="+v)
	}
	sort.Strings(envList)

	labels := map[string]string{
		"omeluvo.zone/server-id":   spec.ServerID,
		"omeluvo.zone/server-name": spec.Name,
	}
	for k, v := range spec.Labels {
		labels[k] = v
	}

	volumes := spec.Volumes
	if len(volumes) == 0 && spec.ServerID != "" {
		volumes = []VolumeBind{{Volume: VolumeName(spec.ServerID), Mount: "/data"}}
	}
	binds := make([]string, 0, len(volumes))
	for _, v := range volumes {
		binds = append(binds, v.Volume+":"+v.Mount)
	}

	exposed := map[string]any{}
	portBindings := map[string]any{}
	addPort := func(pb PortBind) {
		proto := pb.Protocol
		if proto == "" {
			proto = "tcp"
		}
		key := fmt.Sprintf("%d/%s", pb.ContainerPort, proto)
		exposed[key] = map[string]any{}
		if pb.HostPort > 0 {
			hostIP := pb.HostIP
			if hostIP == "" {
				hostIP = "0.0.0.0"
			}
			portBindings[key] = []map[string]string{
				{"HostIp": hostIP, "HostPort": fmt.Sprintf("%d", pb.HostPort)},
			}
		}
	}
	if spec.ContainerPort > 0 {
		addPort(PortBind{HostPort: spec.Port, ContainerPort: spec.ContainerPort, Protocol: protocol})
	} else if spec.Port > 0 {
		// Phase 1 shape: host port == container port.
		addPort(PortBind{HostPort: spec.Port, ContainerPort: spec.Port, Protocol: protocol})
	}
	for _, pb := range spec.ExtraPorts {
		addPort(pb)
	}

	// Resource floors/clamps (#78): a spec with MemoryMB/CPULimit
	// <= 0 previously meant Docker "unlimited" — one app could eat
	// the whole VPS. Default to a bounded cap; clamp absurd values.
	memoryMB := spec.MemoryMB
	if memoryMB <= 0 {
		memoryMB = 512
	}
	if memoryMB > 256*1024 {
		memoryMB = 256 * 1024
	}
	cpuLimit := spec.CPULimit
	if cpuLimit <= 0 {
		cpuLimit = 100 // one core
	}
	if cpuLimit > 6400 {
		cpuLimit = 6400
	}
	pids := int64(512)
	payload := map[string]any{
		"Image":        spec.Image,
		"Env":          envList,
		"OpenStdin":    true,
		"AttachStdin":  true,
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          false,
		"Labels":       labels,
		"ExposedPorts": exposed,
		"HostConfig": map[string]any{
			"Binds":        binds,
			"PortBindings": portBindings,
			"Memory":       int64(memoryMB) * 1024 * 1024,
			// MemorySwap == Memory: no swap beyond the RAM limit
			// (#70; Docker's default allows 2x, so a runaway app
			// swaps the whole VPS instead of OOMing in its cgroup).
			"MemorySwap":  int64(memoryMB) * 1024 * 1024,
			"NanoCpus":    int64(cpuLimit) * 10_000_000, // 100% = 1e9
			"PidsLimit":   pids,
			"CapDrop":     []string{"ALL"},
			"CapAdd":      []string{"CHOWN", "DAC_OVERRIDE", "SETUID", "SETGID", "NET_BIND_SERVICE"},
			"SecurityOpt": []string{"no-new-privileges:true"},
			"LogConfig": map[string]any{
				"Type":   "json-file",
				"Config": map[string]string{"max-size": "10m", "max-file": "3"},
			},
			"RestartPolicy": map[string]string{"Name": "unless-stopped"},
		},
	}
	if len(spec.Command) > 0 {
		payload["Cmd"] = spec.Command
	}
	endpoints := map[string]any{}
	if spec.Network != "" {
		ep := map[string]any{}
		if spec.Alias != "" {
			ep["Aliases"] = []string{spec.Alias}
		}
		endpoints[spec.Network] = ep
	}
	if spec.ProxyNetwork != "" {
		ep := map[string]any{}
		if spec.ProxyAlias != "" {
			ep["Aliases"] = []string{spec.ProxyAlias}
		}
		endpoints[spec.ProxyNetwork] = ep
	}
	if len(endpoints) > 0 {
		payload["NetworkingConfig"] = map[string]any{"EndpointsConfig": endpoints}
	}
	return payload
}

// ContainerInfo is the ownership-relevant slice of inspect output.
type ContainerInfo struct {
	ID     string
	Name   string // without leading /
	Image  string
	Status string
	Health string
	IP     string
	Labels map[string]string
}

// InspectFull returns ID/name/image/state/health/IP/labels.
func (c *Client) InspectFull(ctx context.Context, idOrName string) (ContainerInfo, error) {
	resp, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil)
	if err != nil {
		return ContainerInfo{}, err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusOK); err != nil {
		return ContainerInfo{}, err
	}
	var out struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Config struct {
			Image  string            `json:"Image"`
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
		State struct {
			Status string `json:"Status"`
			Health *struct {
				Status string `json:"Status"`
			} `json:"Health"`
		} `json:"State"`
		NetworkSettings struct {
			IPAddress string `json:"IPAddress"`
			Networks  map[string]struct {
				IPAddress string `json:"IPAddress"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return ContainerInfo{}, err
	}
	info := ContainerInfo{
		ID: out.ID, Name: strings.TrimPrefix(out.Name, "/"),
		Image: out.Config.Image, Status: out.State.Status,
		Labels: out.Config.Labels, IP: out.NetworkSettings.IPAddress,
	}
	if out.State.Health != nil {
		info.Health = out.State.Health.Status
	}
	if info.IP == "" {
		names := make([]string, 0, len(out.NetworkSettings.Networks))
		for name := range out.NetworkSettings.Networks {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if v := out.NetworkSettings.Networks[name].IPAddress; v != "" {
				info.IP = v
				break
			}
		}
	}
	return info, nil
}

// OwnedBy reports whether an existing container may be treated as
// ours for spec (#78): the omeluvo labels must match when present.
// A container with no omeluvo server-id label is only adoptable
// when its name is exactly the deterministic oz- name we asked for
// (pre-label legacy containers / recreate flow); a container
// labelled for a DIFFERENT app, or an unlabelled container squatting
// a name that is not our deterministic name, is never force-removed
// or adopted.
func OwnedBy(info ContainerInfo, spec Spec, wantName string) bool {
	if sid := info.Labels["omeluvo.zone/server-id"]; sid != "" {
		return spec.ServerID != "" && sid == spec.ServerID
	}
	if spec.ServerID == "" {
		// Proxy: require the proxy label, or an unlabelled legacy
		// oz-proxy (name is ours by construction).
		return info.Labels["omeluvo.zone/proxy"] == "true" || info.Name == wantName
	}
	return info.Name == wantName && strings.HasPrefix(info.Name, "oz-")
}

// ValidateBind checks one volume bind (#78): volume names are a
// single safe token; mounts are absolute container paths without
// ':' (bind-option injection) or NUL.
func ValidateBind(v VolumeBind) error {
	if v.Volume == "" || len(v.Volume) > 128 {
		return fmt.Errorf("invalid volume name %q", v.Volume)
	}
	for i, r := range v.Volume {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
			r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-'
		if !ok || i == 0 && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return fmt.Errorf("invalid volume name %q", v.Volume)
		}
	}
	if !strings.HasPrefix(v.Mount, "/") || strings.ContainsAny(v.Mount, ":\x00") {
		return fmt.Errorf("invalid volume mount %q", v.Mount)
	}
	for _, seg := range strings.Split(v.Mount, "/") {
		if seg == ".." {
			return fmt.Errorf("invalid volume mount %q", v.Mount)
		}
	}
	return nil
}

// Create creates (but does not start) the container; returns its ID.
// An existing container with the same deterministic name is removed
// first — but only when it is provably ours (OwnedBy, #78); a
// foreign container squatting the name is an error, never a
// force-remove.
func (c *Client) Create(ctx context.Context, spec Spec) (string, error) {
	name := spec.ContainerName
	if name == "" {
		name = ContainerName(spec.ServerID)
	}
	for _, v := range spec.Volumes {
		if err := ValidateBind(v); err != nil {
			return "", err
		}
	}
	if info, err := c.InspectFull(ctx, name); err == nil && info.ID != "" {
		if !OwnedBy(info, spec, name) {
			return "", fmt.Errorf("container name %s is taken by an unmanaged container (id %.12s, image %s); refusing to remove it",
				name, info.ID, info.Image)
		}
		if err := c.Remove(ctx, info.ID, false); err != nil {
			return "", fmt.Errorf("remove previous container %s: %w", name, err)
		}
	}
	resp, err := c.do(ctx, http.MethodPost,
		"/containers/create?name="+url.QueryEscape(name), CreatePayload(spec))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusCreated); err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	return out.ID, nil
}

func (c *Client) post(ctx context.Context, path string, want ...int) error {
	resp, err := c.do(ctx, http.MethodPost, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return check(resp, want...)
}

// Start starts a container (already-started is success).
func (c *Client) Start(ctx context.Context, id string) error {
	return c.post(ctx, "/containers/"+url.PathEscape(id)+"/start", http.StatusNoContent, http.StatusNotModified)
}

// Stop gracefully stops a container (SIGTERM, then SIGKILL after timeout).
func (c *Client) Stop(ctx context.Context, id string, timeoutSec int) error {
	return c.post(ctx, fmt.Sprintf("/containers/%s/stop?t=%d", url.PathEscape(id), timeoutSec),
		http.StatusNoContent, http.StatusNotModified)
}

// Restart restarts a container.
func (c *Client) Restart(ctx context.Context, id string, timeoutSec int) error {
	return c.post(ctx, fmt.Sprintf("/containers/%s/restart?t=%d", url.PathEscape(id), timeoutSec),
		http.StatusNoContent)
}

// Kill sends SIGKILL.
func (c *Client) Kill(ctx context.Context, id string) error {
	return c.post(ctx, "/containers/"+url.PathEscape(id)+"/kill", http.StatusNoContent)
}

// Remove force-removes the container; optionally its data volume too.
func (c *Client) Remove(ctx context.Context, id string, removeVolume bool) error {
	resp, err := c.do(ctx, http.MethodDelete,
		"/containers/"+url.PathEscape(id)+"?force=true&v=false", nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if err := check(resp, http.StatusNoContent, http.StatusNotFound); err != nil {
		return err
	}
	if removeVolume {
		// Volume name derives from server id, but Remove only knows the
		// container; callers use RemoveVolumeByServer for the volume.
		_ = removeVolume
	}
	return nil
}

// RemoveVolumeByServer deletes the server's data volume (best effort).
func (c *Client) RemoveVolumeByServer(ctx context.Context, serverID string) error {
	resp, err := c.do(ctx, http.MethodDelete,
		"/volumes/"+url.PathEscape(VolumeName(serverID))+"?force=true", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return check(resp, http.StatusNoContent, http.StatusNotFound)
}

// Inspect returns container ID and Docker state status ("running", ...).
func (c *Client) Inspect(ctx context.Context, idOrName string) (id, status string, err error) {
	resp, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusOK); err != nil {
		return "", "", err
	}
	var out struct {
		ID    string `json:"Id"`
		State struct {
			Status  string `json:"Status"`
			Running bool   `json:"Running"`
		} `json:"State"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", err
	}
	return out.ID, out.State.Status, nil
}

// StreamLogs follows container logs, calling onLine per output line until
// ctx is cancelled or the stream ends. Docker multiplexes stdout/stderr
// with 8-byte frame headers when TTY is off; frames are demultiplexed.
func (c *Client) StreamLogs(ctx context.Context, id string, tail int, onLine func(string)) error {
	path := fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&follow=1&tail=%d",
		url.PathEscape(id), tail)
	resp, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusOK); err != nil {
		return err
	}
	return demuxLogs(resp.Body, onLine)
}

// maxLogLineBytes caps one pending console line (#78): a container
// printing an endless line without '\n' previously grew the agent's
// pending buffer without bound. Overlong lines are flushed in
// truncated chunks and the remainder discarded until the newline.
const maxLogLineBytes = 64 << 10

type logLineSplitter struct {
	pending    strings.Builder
	discarding bool // inside an overlong line: drop until '\n'
	onLine     func(string)
}

func (l *logLineSplitter) emit(chunk []byte) {
	for len(chunk) > 0 {
		if l.discarding {
			i := indexByte(chunk, '\n')
			if i < 0 {
				return
			}
			chunk = chunk[i+1:]
			l.discarding = false
			continue
		}
		i := indexByte(chunk, '\n')
		if i < 0 {
			l.pending.Write(chunk)
			if l.pending.Len() > maxLogLineBytes {
				l.onLine(l.pending.String()[:maxLogLineBytes] + "…[truncated]")
				l.pending.Reset()
				l.discarding = true
			}
			return
		}
		l.pending.Write(chunk[:i])
		line := l.pending.String()
		if len(line) > maxLogLineBytes {
			line = line[:maxLogLineBytes] + "…[truncated]"
		}
		l.onLine(strings.TrimRight(line, "\r"))
		l.pending.Reset()
		chunk = chunk[i+1:]
	}
}

func (l *logLineSplitter) flush() {
	if l.pending.Len() > 0 {
		line := l.pending.String()
		if len(line) > maxLogLineBytes {
			line = line[:maxLogLineBytes] + "…[truncated]"
		}
		l.onLine(line)
		l.pending.Reset()
	}
}

func indexByte(b []byte, c byte) int {
	for i, v := range b {
		if v == c {
			return i
		}
	}
	return -1
}

// demuxLogs reads Docker's multiplexed log stream (or plain text when the
// stream is not framed) and emits complete lines.
func demuxLogs(r io.Reader, onLine func(string)) error {
	br := bufio.NewReader(r)
	splitter := &logLineSplitter{onLine: onLine}
	header := make([]byte, 8)
	for {
		_, err := io.ReadFull(br, header)
		if err != nil {
			splitter.flush()
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		// Frame header: stream byte 0/1/2, 3 zero bytes, uint32 length.
		if header[0] > 2 || header[1] != 0 || header[2] != 0 || header[3] != 0 {
			// Not framed (TTY container): treat as plain text.
			splitter.emit(header)
			buf := make([]byte, 4096)
			for {
				n, rerr := br.Read(buf)
				if n > 0 {
					splitter.emit(buf[:n])
				}
				if rerr != nil {
					splitter.flush()
					if rerr == io.EOF {
						return nil
					}
					return rerr
				}
			}
		}
		size := binary.BigEndian.Uint32(header[4:8])
		if size > 16<<20 {
			return fmt.Errorf("docker log frame too large: %d", size)
		}
		// Stream the frame in bounded pieces instead of allocating
		// the whole (up to 16 MiB) payload at once.
		remaining := int64(size)
		buf := make([]byte, 32<<10)
		for remaining > 0 {
			want := int64(len(buf))
			if remaining < want {
				want = remaining
			}
			n, rerr := io.ReadFull(br, buf[:want])
			if n > 0 {
				splitter.emit(buf[:n])
				remaining -= int64(n)
			}
			if rerr != nil {
				return rerr
			}
		}
	}
}

// SendStdin writes one console command line to the container's stdin via
// the attach endpoint (raw hijacked connection over the unix socket).
func (c *Client) SendStdin(ctx context.Context, id, line string) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	path := "/containers/" + url.PathEscape(id) + "/attach?stream=1&stdin=1&stdout=0&stderr=0"
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n", path)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("docker attach: %s", resp.Status)
	}
	if _, err := io.WriteString(conn, strings.TrimRight(line, "\r\n")+"\n"); err != nil {
		return err
	}
	// Give the daemon a moment to forward stdin before closing.
	time.Sleep(100 * time.Millisecond)
	return nil
}

// Stats returns a one-shot resource snapshot.
func (c *Client) Stats(ctx context.Context, id string) (Stats, error) {
	resp, err := c.do(ctx, http.MethodGet,
		"/containers/"+url.PathEscape(id)+"/stats?stream=false", nil)
	if err != nil {
		return Stats{}, err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusOK); err != nil {
		return Stats{}, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return Stats{}, err
	}
	return parseStats(body)
}

// parseStats converts one Docker stats payload (cgroup v1 or v2, #70).
//
// Memory: v1 reports page cache as stats.cache, v2 as
// stats.inactive_file; like `docker stats`, subtract whichever is
// present so reclaimable cache is not counted as app memory.
//
// CPU: v1 gives system_cpu_usage for the delta ratio. On cgroup v2
// system_cpu_usage is often 0 and online_cpus absent, so fall back to
// cpu_delta / wall-clock between the read/preread timestamps (percent
// of one core, same scale as the ratio formula).
func parseStats(body []byte) (Stats, error) {
	var raw struct {
		Read     string `json:"read"`
		PreRead  string `json:"preread"`
		CPUStats struct {
			CPUUsage struct {
				TotalUsage  uint64   `json:"total_usage"`
				PercpuUsage []uint64 `json:"percpu_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64 `json:"system_cpu_usage"`
			OnlineCPUs     int    `json:"online_cpus"`
		} `json:"cpu_stats"`
		PreCPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64 `json:"system_cpu_usage"`
		} `json:"precpu_stats"`
		MemoryStats struct {
			Usage uint64 `json:"usage"`
			Limit uint64 `json:"limit"`
			Stats struct {
				Cache        uint64 `json:"cache"`
				InactiveFile uint64 `json:"inactive_file"`
			} `json:"stats"`
		} `json:"memory_stats"`
		Networks map[string]struct {
			RxBytes uint64 `json:"rx_bytes"`
			TxBytes uint64 `json:"tx_bytes"`
		} `json:"networks"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return Stats{}, err
	}
	var out Stats
	cpuDelta := float64(raw.CPUStats.CPUUsage.TotalUsage) - float64(raw.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(raw.CPUStats.SystemCPUUsage) - float64(raw.PreCPUStats.SystemCPUUsage)
	switch {
	case cpuDelta > 0 && sysDelta > 0:
		cpus := raw.CPUStats.OnlineCPUs
		if cpus == 0 {
			cpus = len(raw.CPUStats.CPUUsage.PercpuUsage)
		}
		if cpus == 0 {
			cpus = 1
		}
		out.CPUPercent = (cpuDelta / sysDelta) * float64(cpus) * 100
	case cpuDelta > 0:
		// cgroup v2: no system_cpu_usage; use read/preread wall clock.
		read, err1 := time.Parse(time.RFC3339Nano, raw.Read)
		pre, err2 := time.Parse(time.RFC3339Nano, raw.PreRead)
		if err1 == nil && err2 == nil {
			if elapsed := read.Sub(pre).Nanoseconds(); elapsed > 0 {
				out.CPUPercent = cpuDelta / float64(elapsed) * 100
			}
		}
	}
	used := raw.MemoryStats.Usage
	cache := raw.MemoryStats.Stats.Cache
	if cache == 0 {
		cache = raw.MemoryStats.Stats.InactiveFile // cgroup v2
	}
	if cache < used {
		used -= cache
	}
	out.MemoryMB = float64(used) / (1024 * 1024)
	if raw.MemoryStats.Limit > 0 {
		out.MemoryPct = float64(used) / float64(raw.MemoryStats.Limit) * 100
	}
	for _, n := range raw.Networks {
		out.NetRxMB += float64(n.RxBytes) / (1024 * 1024)
		out.NetTxMB += float64(n.TxBytes) / (1024 * 1024)
	}
	return out, nil
}

// EnsureNetwork creates a bridge network when missing (idempotent).
func (c *Client) EnsureNetwork(ctx context.Context, name string) error {
	resp, err := c.do(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
	}
	resp, err = c.do(ctx, http.MethodPost, "/networks/create", map[string]any{
		"Name":   name,
		"Driver": "bridge",
		"Labels": map[string]string{"omeluvo.zone/managed": "true"},
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// 409 = already exists (race), fine.
	return check(resp, http.StatusCreated, http.StatusConflict)
}

// RemoveNetwork deletes a network (best effort; missing is success).
func (c *Client) RemoveNetwork(ctx context.Context, name string) error {
	resp, err := c.do(ctx, http.MethodDelete, "/networks/"+url.PathEscape(name), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return check(resp, http.StatusNoContent, http.StatusNotFound)
}

// RemoveVolume deletes a named volume (best effort; missing is success).
func (c *Client) RemoveVolume(ctx context.Context, name string) error {
	resp, err := c.do(ctx, http.MethodDelete,
		"/volumes/"+url.PathEscape(name)+"?force=true", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return check(resp, http.StatusNoContent, http.StatusNotFound)
}

// InspectDetail returns ID, state, health status ("" = no healthcheck)
// and the first network IP of a container (audit #13 readiness).
func (c *Client) InspectDetail(ctx context.Context, idOrName string) (id, status, health, ip string, err error) {
	info, err := c.InspectFull(ctx, idOrName)
	if err != nil {
		return "", "", "", "", err
	}
	return info.ID, info.Status, info.Health, info.IP, nil
}

// BuildImage builds an image from a tar build context via the Engine
// API (POST /build), streaming build output lines to onLine. Embedded
// stream errors are surfaced (audit #13 git deploy).
func (c *Client) BuildImage(ctx context.Context, image string, contextTar io.Reader, onLine func(string)) error {
	// Build resource limits (#78): a hostile/broken Dockerfile must
	// not consume the whole VPS. Network stays default (builds pull
	// base images / npm packages); CPU/memory are capped. The caller
	// additionally bounds wall-clock with a context timeout.
	q := url.Values{
		"t": {image}, "dockerfile": {"Dockerfile"}, "rm": {"1"},
		"memory":    {fmt.Sprint(2 << 30)}, // 2 GiB
		"memswap":   {fmt.Sprint(2 << 30)}, // no swap beyond RAM
		"cpuperiod": {"100000"},
		"cpuquota":  {"200000"}, // 2 cores
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://docker/build?"+q.Encode(), contextTar)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusOK); err != nil {
		return err
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var entry struct {
			Stream string `json:"stream"`
			Error  string `json:"error"`
		}
		if err := dec.Decode(&entry); err != nil {
			break
		}
		if entry.Error != "" {
			return fmt.Errorf("docker build: %s", strings.TrimSpace(entry.Error))
		}
		if onLine != nil && entry.Stream != "" {
			for _, line := range strings.Split(strings.TrimRight(entry.Stream, "\n"), "\n") {
				if line != "" {
					onLine(line)
				}
			}
		}
	}
	return nil
}
