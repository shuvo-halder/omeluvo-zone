package channel

// Reverse proxy (Phase 2): the agent runs one Caddy container (oz-proxy)
// on the customer VPS publishing 80/443, attached to the shared oz-proxy
// Docker network where every app's main service has an oz-<id>-main alias.
// Domain routes are pushed as a full Caddy JSON config via Caddy's admin
// API on a unix socket inside the oz-proxy-config volume (#62) — never
// TCP, so app containers on the shared network cannot reach it and
// rewrite routing. (Apps can still reach each other's main service on
// oz-proxy; per-app proxy networks are future work.) Caddy obtains/renews Let's
// Encrypt certificates automatically for routed domains (auto-SSL) and
// persists config/certs in oz-proxy-config / oz-proxy-data volumes.
//
// Conflict rule: if 80/443 are already bound by something else (the
// customer's own Nginx/Apache) and our proxy is not running, we refuse
// with a clear error instead of breaking their sites; apps keep working
// in proxy-less host-port mode.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/omeluvo-zone/agent/internal/docker"
)

const caddyImage = "caddy:2"

// BuildCaddyConfig renders the Caddy JSON config for a route set.
// Exported for tests: each domain gets an HTTPS route to its upstream;
// Caddy's automatic HTTPS handles certificates for the hostnames.
func BuildCaddyConfig(routes []ProxyRoute) map[string]any {
	caddyRoutes := make([]any, 0, len(routes))
	for _, route := range routes {
		caddyRoutes = append(caddyRoutes, map[string]any{
			"match": []any{map[string]any{"host": []string{route.Domain}}},
			"handle": []any{map[string]any{
				"handler":   "reverse_proxy",
				"upstreams": []any{map[string]any{"dial": route.Upstream}},
			}},
			"terminal": true,
		})
	}
	return map[string]any{
		"admin": map[string]any{"listen": "unix//config/caddy-admin.sock"},
		"apps": map[string]any{
			"http": map[string]any{
				"servers": map[string]any{
					"srv0": map[string]any{
						"listen": []string{":80", ":443"},
						"routes": caddyRoutes,
					},
				},
			},
		},
	}
}

// handleProxySync ensures the proxy exists (when routes exist) and loads
// the full route set, reporting per-domain status back to the panel.
func (m *Manager) handleProxySync(ctx context.Context, cmd Command) {
	err := m.syncProxy(ctx, cmd.Routes)
	for _, route := range cmd.Routes {
		status := "active"
		if err != nil {
			status = "error"
		}
		m.emit(Message{Type: "event", Event: "proxy_result", ServerID: route.ServerID,
			Domain: route.Domain, ProxyStatus: status, CommandID: cmd.CommandID,
			OK: boolPtr(err == nil), Error: errString(err)})
	}
	if cmd.Server.ID != "" {
		m.result(cmd, "", "", err)
	} else if err != nil {
		m.logger.Error("proxy sync failed", "error", err)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (m *Manager) syncProxy(ctx context.Context, routes []ProxyRoute) error {
	if len(routes) == 0 {
		// No domains: leave a running proxy alone (it may hold certs), but
		// clear its routes if it is up so stale domains stop resolving.
		if _, state, err := m.docker.Inspect(ctx, proxyContainer); err == nil && state == "running" {
			return m.loadCaddyConfig(ctx, routes)
		}
		return nil
	}
	if err := m.ensureProxy(ctx); err != nil {
		return err
	}
	return m.loadCaddyConfig(ctx, routes)
}

// ensureProxy creates/starts the Caddy container, refusing on 80/443
// conflicts with pre-existing services.
func (m *Manager) ensureProxy(ctx context.Context) error {
	if info, err := m.docker.InspectFull(ctx, proxyContainer); err == nil {
		// Never adopt/start a foreign container squatting oz-proxy
		// (#78): it must carry our proxy label (or be an unlabelled
		// legacy oz-proxy).
		if !docker.OwnedBy(info, docker.Spec{}, proxyContainer) {
			return fmt.Errorf("container name %s is taken by an unmanaged container (image %s); refusing to adopt it as the reverse proxy",
				proxyContainer, info.Image)
		}
		if info.Status == "running" {
			return nil
		}
		return m.docker.Start(ctx, info.ID)
	}
	for _, port := range []int{80, 443} {
		if !m.portFree(port) {
			return fmt.Errorf("port %d is already in use on this VPS (another web server?); "+
				"domain routing is unavailable until it is free — apps still work via their host port", port)
		}
	}
	if err := m.docker.EnsureNetwork(ctx, proxyNetwork); err != nil {
		return fmt.Errorf("proxy network: %w", err)
	}
	if err := m.docker.EnsureImage(ctx, caddyImage); err != nil {
		return err
	}
	id, err := m.docker.Create(ctx, docker.Spec{
		Name:          "Omeluvo Zone reverse proxy",
		ContainerName: proxyContainer,
		Image:         caddyImage,
		MemoryMB:      256,
		CPULimit:      50,
		// Resume the autosaved config (routes+certs) when present.
		Command: []string{"sh", "-c",
			"if [ -f /config/caddy/autosave.json ]; then exec caddy run --resume; " +
				"else exec caddy run --config /etc/caddy/Caddyfile --adapter caddyfile; fi"},
		Volumes: []docker.VolumeBind{
			{Volume: "oz-proxy-data", Mount: "/data"},
			{Volume: "oz-proxy-config", Mount: "/config"},
		},
		ExtraPorts: []docker.PortBind{
			{HostPort: 80, ContainerPort: 80},
			{HostPort: 443, ContainerPort: 443},
		},
		Network: proxyNetwork,
		Alias:   "caddy",
		Labels:  map[string]string{"omeluvo.zone/proxy": "true"},
	})
	if err != nil {
		return fmt.Errorf("create proxy: %w", err)
	}
	if err := m.docker.Start(ctx, id); err != nil {
		return fmt.Errorf("start proxy: %w", err)
	}
	return nil
}

// caddyAdminClient returns an HTTP client + base URL for the admin
// API: the unix socket in the proxy config volume when reachable,
// else the legacy 127.0.0.1:2019 publish (pre-#62 proxy containers,
// whose first load with the new config moves admin to the socket).
func (m *Manager) caddyAdminClient(ctx context.Context) (*http.Client, string) {
	if m.docker != nil {
		if mp, err := m.docker.VolumeMountpoint(ctx, "oz-proxy-config"); err == nil {
			sock := filepath.Join(mp, "caddy-admin.sock")
			if conn, err := net.DialTimeout("unix", sock, time.Second); err == nil {
				conn.Close()
				return &http.Client{
					Timeout: 10 * time.Second,
					Transport: &http.Transport{
						DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
							var d net.Dialer
							return d.DialContext(ctx, "unix", sock)
						},
					},
				}, "http://caddy-admin"
			}
		}
	}
	return m.http, m.proxyAdminURL
}

// loadCaddyConfig pushes the route set to Caddy's admin API, waiting for
// the admin endpoint to come up after a fresh start.
func (m *Manager) loadCaddyConfig(ctx context.Context, routes []ProxyRoute) error {
	body, err := json.Marshal(BuildCaddyConfig(routes))
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for {
		client, base := m.caddyAdminClient(ctx)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			base+"/load", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err == nil {
			detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("caddy admin load: %s: %s", resp.Status, string(detail))
			// A config rejection will not fix itself by retrying.
			if resp.StatusCode == http.StatusBadRequest {
				return lastErr
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("caddy admin API unreachable: %w", lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
