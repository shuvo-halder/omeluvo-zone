package httpapi

// Audit issue #2: X-Forwarded-For must only be honoured from trusted
// proxies (TRUSTED_PROXIES), otherwise rate limits / session IPs / node
// IPs are spoofable by rotating the header.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func clientIPServer(t *testing.T, trusted string) *Server {
	t.Helper()
	cfg := config.Config{
		WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:8080",
		TrustedProxies: trusted,
	}
	return New(cfg, store.NewMemoryStore(), log.New(io.Discard, "", 0))
}

func TestClientIPSpoofedXFFFromUntrustedIgnored(t *testing.T) {
	// Default: trust nobody.
	s := clientIPServer(t, "")
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "198.51.100.23:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	if got := s.clientIP(req); got != "198.51.100.23" {
		t.Fatalf("untrusted XFF believed: got %q want peer 198.51.100.23", got)
	}

	// Trusted range configured, but this peer is outside it.
	s = clientIPServer(t, "10.0.0.0/8")
	if got := s.clientIP(req); got != "198.51.100.23" {
		t.Fatalf("XFF from non-proxy peer believed: got %q", got)
	}
}

func TestClientIPTrustedProxyYieldsRealClient(t *testing.T) {
	s := clientIPServer(t, "10.0.0.0/8, 172.28.0.2/32")
	cases := []struct{ remote, xff, want string }{
		// Caddy (trusted) forwards the real client.
		{"172.28.0.2:443", "203.0.113.7", "203.0.113.7"},
		// Client prepended a spoofed entry; the rightmost untrusted
		// hop (appended by the trusted proxy) is the real client.
		{"10.0.0.5:1234", "1.2.3.4, 203.0.113.7", "203.0.113.7"},
		// Two trusted hops in the chain are skipped.
		{"10.0.0.5:1234", "203.0.113.7, 10.0.0.9", "203.0.113.7"},
		// Every hop trusted: leftmost wins.
		{"10.0.0.5:1234", "10.0.0.1, 10.0.0.9", "10.0.0.1"},
		// No XFF from a trusted peer: the peer itself.
		{"10.0.0.5:1234", "", "10.0.0.5"},
		// Malformed XFF is ignored, never believed.
		{"10.0.0.5:1234", "not-an-ip", "10.0.0.5"},
		// IPv6 client via trusted IPv4 proxy.
		{"10.0.0.5:1234", "2001:db8::7", "2001:db8::7"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = tc.remote
		if tc.xff != "" {
			req.Header.Set("X-Forwarded-For", tc.xff)
		}
		if got := s.clientIP(req); got != tc.want {
			t.Errorf("remote=%s xff=%q: got %q want %q", tc.remote, tc.xff, got, tc.want)
		}
	}
}

func TestRateLimitTripsDespiteRotatingXFF(t *testing.T) {
	cfg := config.Config{
		WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:8080",
		RateLimitAuthPerMinute: 3,
		// TrustedProxies empty: rotating XFF must not mint new buckets.
	}
	h := New(cfg, store.NewMemoryStore(), log.New(io.Discard, "", 0)).Handler()
	login := func(xff string) int {
		body, _ := json.Marshal(map[string]any{
			"email": "nobody@example.com", "password": "password123"})
		req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "198.51.100.23:5555"
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 0; i < 3; i++ {
		if code := login(fmt.Sprintf("203.0.113.%d", i+1)); code == http.StatusTooManyRequests {
			t.Fatalf("request %d limited too early", i)
		}
	}
	if code := login("203.0.113.99"); code != http.StatusTooManyRequests {
		t.Fatalf("4th login with fresh XFF: got %d, want 429 (XFF rotation bypassed rate limit)", code)
	}
}
