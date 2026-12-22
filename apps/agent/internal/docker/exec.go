package docker

// Phase 3 Engine additions: volume inspect, exec (capture + TTY), listing.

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
	"strings"
	"time"
)

// VolumeMountpoint returns the host path of a named volume. The agent runs
// as root (systemd) on the customer VPS, so it can read/write volume data
// directly for the file manager and backups.
func (c *Client) VolumeMountpoint(ctx context.Context, name string) (string, error) {
	resp, err := c.do(ctx, http.MethodGet, "/volumes/"+url.PathEscape(name), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusOK); err != nil {
		return "", err
	}
	var out struct {
		Mountpoint string `json:"Mountpoint"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if out.Mountpoint == "" {
		return "", fmt.Errorf("volume %s has no mountpoint", name)
	}
	return out.Mountpoint, nil
}

// ManagedContainer is one Omeluvo-labelled container.
type ManagedContainer struct {
	ID       string
	ServerID string
	Service  string
	State    string
}

// ListManaged returns containers carrying the omeluvo.zone/server-id label.
func (c *Client) ListManaged(ctx context.Context) ([]ManagedContainer, error) {
	filters := url.QueryEscape(`{"label":["omeluvo.zone/server-id"]}`)
	resp, err := c.do(ctx, http.MethodGet, "/containers/json?all=1&filters="+filters, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusOK); err != nil {
		return nil, err
	}
	var raw []struct {
		ID     string            `json:"Id"`
		State  string            `json:"State"`
		Labels map[string]string `json:"Labels"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}
	out := make([]ManagedContainer, 0, len(raw))
	for _, r := range raw {
		out = append(out, ManagedContainer{
			ID: r.ID, ServerID: r.Labels["omeluvo.zone/server-id"],
			Service: r.Labels["omeluvo.zone/service"], State: r.State,
		})
	}
	return out, nil
}

// ExecCreate creates an exec instance; returns its ID.
func (c *Client) ExecCreate(ctx context.Context, containerID string, cmd []string, tty bool) (string, error) {
	resp, err := c.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(containerID)+"/exec", map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true,
		"Tty": tty, "Cmd": cmd,
	})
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

// ExecStart hijacks the exec stream. Caller owns the returned conn; read
// from the returned reader (it may hold buffered bytes), write to conn.
func (c *Client) ExecStart(ctx context.Context, execID string, tty bool) (net.Conn, *bufio.Reader, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return nil, nil, err
	}
	body, _ := json.Marshal(map[string]any{"Detach": false, "Tty": tty})
	path := "/exec/" + url.PathEscape(execID) + "/start"
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n%s",
		path, len(body), body)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(br, 4096))
		conn.Close()
		return nil, nil, fmt.Errorf("docker exec start: %s %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return conn, br, nil
}

// ExecResize resizes a TTY exec session.
func (c *Client) ExecResize(ctx context.Context, execID string, cols, rows int) error {
	path := fmt.Sprintf("/exec/%s/resize?h=%d&w=%d", url.PathEscape(execID), rows, cols)
	return c.post(ctx, path, http.StatusOK, http.StatusNoContent)
}

// ExecExitCode returns the exit code of a finished exec (Running=false).
func (c *Client) ExecExitCode(ctx context.Context, execID string) (int, bool, error) {
	resp, err := c.do(ctx, http.MethodGet, "/exec/"+url.PathEscape(execID)+"/json", nil)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()
	if err := check(resp, http.StatusOK); err != nil {
		return 0, false, err
	}
	var out struct {
		Running  bool `json:"Running"`
		ExitCode int  `json:"ExitCode"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, false, err
	}
	return out.ExitCode, out.Running, nil
}

// ExecCapture runs a command (no TTY) and returns combined output + exit
// code. Output is capped; the command is killed by ctx deadline.
func (c *Client) ExecCapture(ctx context.Context, containerID string, cmd []string, maxBytes int64) (string, int, error) {
	execID, err := c.ExecCreate(ctx, containerID, cmd, false)
	if err != nil {
		return "", -1, err
	}
	conn, br, err := c.ExecStart(ctx, execID, false)
	if err != nil {
		return "", -1, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(deadline)
	} else {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Minute))
	}
	var buf bytes.Buffer
	// Demultiplex 8-byte frame headers; tolerate plain streams.
	header := make([]byte, 8)
	for {
		_, err := io.ReadFull(br, header)
		if err != nil {
			break
		}
		if header[0] > 2 || header[1] != 0 || header[2] != 0 || header[3] != 0 {
			buf.Write(header)
			_, _ = io.Copy(&cappedWriter{w: &buf, max: maxBytes}, br)
			break
		}
		size := binary.BigEndian.Uint32(header[4:8])
		if size > 64<<20 {
			return buf.String(), -1, fmt.Errorf("exec frame too large")
		}
		if _, err := io.CopyN(&cappedWriter{w: &buf, max: maxBytes}, br, int64(size)); err != nil {
			break
		}
		if int64(buf.Len()) >= maxBytes {
			break
		}
	}
	code, _, err := c.ExecExitCode(ctx, execID)
	if err != nil {
		return buf.String(), -1, nil // output still useful
	}
	return buf.String(), code, nil
}

type cappedWriter struct {
	w   io.Writer
	max int64
	n   int64
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.n >= c.max {
		return len(p), nil
	}
	if c.n+int64(len(p)) > c.max {
		p = p[:c.max-c.n]
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return len(p), err
}
