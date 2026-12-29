// Package client talks to the Omeluvo Zone panel API on behalf of the agent.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/omeluvo-zone/agent/internal/sysinfo"
)

// Client is a panel API client.
type Client struct {
	PanelURL string
	HTTP     *http.Client
}

// IsLoopbackHost reports whether host is localhost or a loopback IP.
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidatePanelURL enforces TLS to the panel (#78): https/wss
// everywhere except loopback (local dev). The agent token, join
// token and app secrets ride this channel; a non-loopback http://
// panel URL (typo, downgrade, hostile installer flag) would expose
// them in cleartext and let a MITM issue host commands.
func ValidatePanelURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return fmt.Errorf("panel URL %q is not a valid URL", raw)
	}
	if u.User != nil {
		return fmt.Errorf("panel URL must not contain credentials")
	}
	switch u.Scheme {
	case "https", "wss":
		return nil
	case "http", "ws":
		if IsLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("panel URL must be https (http allowed only for loopback dev): %q", raw)
	default:
		return fmt.Errorf("panel URL scheme %q is not supported (use https)", u.Scheme)
	}
}

// New returns a Client for the given panel base URL (no trailing slash).
// Callers validate with ValidatePanelURL first; postJSON re-checks so
// no code path can send credentials over cleartext by accident.
func New(panelURL string) *Client {
	return &Client{
		PanelURL: strings.TrimRight(panelURL, "/"),
		HTTP:     &http.Client{Timeout: 30 * time.Second},
	}
}

// TLSMaterial is the agent's mTLS identity for REST calls (#63: the
// REST client must use the same CA/cert as the WS channel, otherwise
// cert rotation silently falls back to system roots + no client cert).
type TLSMaterial struct {
	CAFile, CertFile, KeyFile string
	CAPEM, CertPEM, KeyPEM    string
}

// NewWithTLS returns a Client presenting the agent certificate and
// verifying the panel against the panel CA when material is present.
func NewWithTLS(panelURL string, m TLSMaterial) (*Client, error) {
	if err := ValidatePanelURL(panelURL); err != nil {
		return nil, err
	}
	c := New(panelURL)
	if m.CAFile == "" && m.CertFile == "" && m.CertPEM == "" && m.CAPEM == "" {
		return c, nil
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	caPEM := []byte(m.CAPEM)
	if m.CAFile != "" {
		data, err := os.ReadFile(m.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read panel CA: %w", err)
		}
		caPEM = data
	}
	if len(caPEM) > 0 {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("panel CA PEM did not parse")
		}
		tlsCfg.RootCAs = pool
	}
	switch {
	case m.CertFile != "" || m.KeyFile != "":
		cert, err := tls.LoadX509KeyPair(m.CertFile, m.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("load agent client cert: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	case m.CertPEM != "" && m.KeyPEM != "":
		cert, err := tls.X509KeyPair([]byte(m.CertPEM), []byte(m.KeyPEM))
		if err != nil {
			return nil, fmt.Errorf("parse agent client cert: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}
	c.HTTP = &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsCfg},
	}
	return c, nil
}

// HTTPError is a non-2xx panel response.
type HTTPError struct {
	StatusCode int
	Body       string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("panel returned %d: %s", e.StatusCode, e.Body)
}

// RegisterRequest is POST /api/v1/agent/register.
type RegisterRequest struct {
	JoinToken    string           `json:"join_token"`
	Hostname     string           `json:"hostname"`
	OS           string           `json:"os"`
	Arch         string           `json:"arch"`
	AgentVersion string           `json:"agent_version"`
	Capacity     sysinfo.Capacity `json:"capacity"`
}

// MTLSMaterial is the panel-issued client certificate bundle (Phase 5).
type MTLSMaterial struct {
	CertPEM   string `json:"cert_pem"`
	KeyPEM    string `json:"key_pem"`
	CAPEM     string `json:"ca_pem"`
	Serial    string `json:"serial"`
	ExpiresAt string `json:"expires_at"`
}

// RegisterResponse carries the node ID and the one-time agent credential.
type RegisterResponse struct {
	NodeID                   string        `json:"node_id"`
	AgentToken               string        `json:"agent_token"`
	HeartbeatIntervalSeconds int           `json:"heartbeat_interval_seconds"`
	MTLS                     *MTLSMaterial `json:"mtls,omitempty"`
}

// RotateCertResponse wraps a freshly issued certificate.
type RotateCertResponse struct {
	MTLS *MTLSMaterial `json:"mtls"`
}

// HeartbeatRequest is POST /api/v1/agent/heartbeat.
type HeartbeatRequest struct {
	AgentVersion string           `json:"agent_version"`
	Capacity     sysinfo.Capacity `json:"capacity"`
}

// HeartbeatResponse is the panel's heartbeat acknowledgement.
type HeartbeatResponse struct {
	OK         bool   `json:"ok"`
	ServerTime string `json:"server_time"`
}

// Register exchanges a single-use join token for a node ID + agent token.
func (c *Client) Register(ctx context.Context, req RegisterRequest) (RegisterResponse, error) {
	var out RegisterResponse
	err := c.postJSON(ctx, "/api/v1/agent/register", "", req, &out)
	return out, err
}

// RotateCert asks the panel to re-issue this node's client certificate.
func (c *Client) RotateCert(ctx context.Context, agentToken string) (RotateCertResponse, error) {
	var out RotateCertResponse
	err := c.postJSON(ctx, "/api/v1/agent/cert/rotate", agentToken, map[string]any{}, &out)
	return out, err
}

// Heartbeat reports liveness and current capacity using the agent token.
func (c *Client) Heartbeat(ctx context.Context, agentToken string, req HeartbeatRequest) (HeartbeatResponse, error) {
	var out HeartbeatResponse
	err := c.postJSON(ctx, "/api/v1/agent/heartbeat", agentToken, req, &out)
	return out, err
}

func (c *Client) postJSON(ctx context.Context, path, bearer string, in, out any) error {
	if err := ValidatePanelURL(c.PanelURL); err != nil {
		return err
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.PanelURL+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		httpReq.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return fmt.Errorf("panel request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read panel response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode panel response: %w", err)
		}
	}
	return nil
}
