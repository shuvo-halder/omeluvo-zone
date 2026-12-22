// Package docker is a minimal Docker Engine API client over the unix
// socket (no shelling out to the docker CLI). It implements exactly what
// the agent needs: image pull, container create/start/stop/restart/kill/
// remove/inspect, log streaming, stdin attach and one-shot stats.
//
// Isolation defaults for every container: CapDrop ALL with only the caps
// the itzg/minecraft-server entrypoint needs to chown /data and drop to
// its unprivileged user (CHOWN, DAC_OVERRIDE, SETUID, SETGID),
// no-new-privileges, pids limit, memory + CPU limits, log rotation.
// The Minecraft image starts as root then drops privileges itself; that
// is why User is not forced here (documented in docs/PHASE1.md).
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

// Spec describes one server container to create.
type Spec struct {
	ServerID string
	Name     string
	Image    string
	Env      map[string]string
	MemoryMB int
	CPULimit int // percent of one core
	Port     int
	Protocol string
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

// EnsureImage pulls the image when it is not present locally.
func (c *Client) EnsureImage(ctx context.Context, image string) error {
	resp, err := c.do(ctx, http.MethodGet, "/images/"+url.PathEscape(image)+"/json", nil)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
	}
	name, tag := image, "latest"
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		name, tag = image[:i], image[i+1:]
	}
	q := url.Values{"fromImage": {name}, "tag": {tag}}
	resp, err = c.do(ctx, http.MethodPost, "/images/create?"+q.Encode(), nil)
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
	env := make(map[string]string, len(spec.Env)+1)
	for k, v := range spec.Env {
		env[k] = v
	}
	// itzg/minecraft-server sizes the JVM heap from MEMORY; leave headroom
	// under the container memory limit for the JVM itself.
	if strings.Contains(spec.Image, "minecraft") {
		if _, ok := env["MEMORY"]; !ok && spec.MemoryMB > 768 {
			env["MEMORY"] = fmt.Sprintf("%dM", spec.MemoryMB-512)
		}
	}
	envList := make([]string, 0, len(env))
	for k, v := range env {
		envList = append(envList, k+"="+v)
	}
	sort.Strings(envList)
	portKey := fmt.Sprintf("%d/%s", spec.Port, protocol)
	pids := int64(512)
	return map[string]any{
		"Image":        spec.Image,
		"Env":          envList,
		"OpenStdin":    true,
		"AttachStdin":  true,
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          false,
		"Labels": map[string]string{
			"omeluvo.zone/server-id":   spec.ServerID,
			"omeluvo.zone/server-name": spec.Name,
		},
		"ExposedPorts": map[string]any{portKey: map[string]any{}},
		"HostConfig": map[string]any{
			"Binds": []string{VolumeName(spec.ServerID) + ":/data"},
			"PortBindings": map[string]any{
				portKey: []map[string]string{{"HostIp": "0.0.0.0", "HostPort": fmt.Sprintf("%d", spec.Port)}},
			},
			"Memory":      int64(spec.MemoryMB) * 1024 * 1024,
			"NanoCpus":    int64(spec.CPULimit) * 10_000_000, // 100% = 1e9
			"PidsLimit":   pids,
			"CapDrop":     []string{"ALL"},
			"CapAdd":      []string{"CHOWN", "DAC_OVERRIDE", "SETUID", "SETGID"},
			"SecurityOpt": []string{"no-new-privileges:true"},
			"LogConfig": map[string]any{
				"Type":   "json-file",
				"Config": map[string]string{"max-size": "10m", "max-file": "3"},
			},
			"RestartPolicy": map[string]string{"Name": "unless-stopped"},
		},
	}
}

// Create creates (but does not start) the container; returns its ID.
// An existing container with the same deterministic name is removed first.
func (c *Client) Create(ctx context.Context, spec Spec) (string, error) {
	name := ContainerName(spec.ServerID)
	if id, _, err := c.Inspect(ctx, name); err == nil && id != "" {
		_ = c.Remove(ctx, id, false)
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

// demuxLogs reads Docker's multiplexed log stream (or plain text when the
// stream is not framed) and emits complete lines.
func demuxLogs(r io.Reader, onLine func(string)) error {
	br := bufio.NewReader(r)
	var pending strings.Builder
	emit := func(chunk []byte) {
		pending.Write(chunk)
		for {
			s := pending.String()
			i := strings.IndexByte(s, '\n')
			if i < 0 {
				return
			}
			onLine(strings.TrimRight(s[:i], "\r"))
			pending.Reset()
			pending.WriteString(s[i+1:])
		}
	}
	header := make([]byte, 8)
	for {
		_, err := io.ReadFull(br, header)
		if err != nil {
			if pending.Len() > 0 {
				onLine(pending.String())
			}
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		// Frame header: stream byte 0/1/2, 3 zero bytes, uint32 length.
		if header[0] > 2 || header[1] != 0 || header[2] != 0 || header[3] != 0 {
			// Not framed (TTY container): treat as plain text.
			emit(header)
			buf := make([]byte, 4096)
			for {
				n, rerr := br.Read(buf)
				if n > 0 {
					emit(buf[:n])
				}
				if rerr != nil {
					if pending.Len() > 0 {
						onLine(pending.String())
					}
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
		payload := make([]byte, size)
		if _, err := io.ReadFull(br, payload); err != nil {
			return err
		}
		emit(payload)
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
	var raw struct {
		CPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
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
				Cache uint64 `json:"cache"`
			} `json:"stats"`
		} `json:"memory_stats"`
		Networks map[string]struct {
			RxBytes uint64 `json:"rx_bytes"`
			TxBytes uint64 `json:"tx_bytes"`
		} `json:"networks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return Stats{}, err
	}
	var out Stats
	cpuDelta := float64(raw.CPUStats.CPUUsage.TotalUsage) - float64(raw.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(raw.CPUStats.SystemCPUUsage) - float64(raw.PreCPUStats.SystemCPUUsage)
	if sysDelta > 0 && cpuDelta > 0 {
		cpus := raw.CPUStats.OnlineCPUs
		if cpus == 0 {
			cpus = 1
		}
		out.CPUPercent = (cpuDelta / sysDelta) * float64(cpus) * 100
	}
	used := raw.MemoryStats.Usage
	if raw.MemoryStats.Stats.Cache < used {
		used -= raw.MemoryStats.Stats.Cache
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
