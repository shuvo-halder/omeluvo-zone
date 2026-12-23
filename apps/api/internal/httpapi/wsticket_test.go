package httpapi

// Audit #5: browser WebSocket tickets + Origin allowlist.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func wsTicketSetup(t *testing.T) (*Server, http.Handler, string, string, string, string) {
	t.Helper()
	s, h := phase5Server(t, nil) // WebOrigin http://localhost:3000
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	token := registerPhase5(t, h, "ws@example.com")
	user, ok := s.store.UserByEmail("ws@example.com")
	if !ok {
		t.Fatal("registered user missing")
	}
	srv1, srv2 := auth.NewID(), auth.NewID()
	for _, id := range []string{srv1, srv2} {
		if err := s.store.CreateServer(store.Server{
			ID: id, OwnerID: user.ID, Name: "app", Status: store.ServerStatusOffline,
			Env: map[string]string{}, Secrets: map[string]string{},
		}); err != nil {
			t.Fatal(err)
		}
	}
	return s, h, ts.URL, token, srv1, srv2
}

func issueTicket(t *testing.T, h http.Handler, token, purpose, serverID string) string {
	t.Helper()
	code, body := doJSON(t, h, "POST", "/api/v1/ws-ticket", token,
		map[string]any{"purpose": purpose, "server_id": serverID})
	if code != http.StatusCreated {
		t.Fatalf("ws-ticket %s: %d %v", purpose, code, body)
	}
	ticket, _ := body["ticket"].(string)
	if ticket == "" {
		t.Fatalf("ws-ticket returned no ticket: %v", body)
	}
	if secs, _ := body["expires_in_seconds"].(float64); secs <= 0 || secs > 60 {
		t.Fatalf("ticket TTL %v, want <=60s", body["expires_in_seconds"])
	}
	return ticket
}

// dialWS returns the HTTP status of the handshake (101 on success).
func dialWS(t *testing.T, base, path, origin string) int {
	t.Helper()
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	conn, resp, err := websocket.DefaultDialer.Dial(
		"ws"+strings.TrimPrefix(base, "http")+path, header)
	if err == nil {
		_ = conn.Close()
		return http.StatusSwitchingProtocols
	}
	if resp == nil {
		t.Fatalf("dial %s: %v (no response)", path, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestWSTicketConsoleFlowAndSingleUse(t *testing.T) {
	_, h, base, token, srv1, _ := wsTicketSetup(t)

	// Issuance requires auth, a known purpose and an owned server.
	if code, _ := doJSON(t, h, "POST", "/api/v1/ws-ticket", "",
		map[string]any{"purpose": "console", "server_id": srv1}); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated ticket: %d, want 401", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/ws-ticket", token,
		map[string]any{"purpose": "admin", "server_id": srv1}); code != http.StatusBadRequest {
		t.Fatalf("bad purpose ticket: %d, want 400", code)
	}
	if code, _ := doJSON(t, h, "POST", "/api/v1/ws-ticket", token,
		map[string]any{"purpose": "console", "server_id": auth.NewID()}); code != http.StatusNotFound {
		t.Fatalf("unknown server ticket: %d, want 404", code)
	}

	ticket := issueTicket(t, h, token, "console", srv1)
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/console?ticket="+ticket,
		"http://localhost:3000"); code != http.StatusSwitchingProtocols {
		t.Fatalf("console with ticket + allowed origin: %d, want 101", code)
	}
	// Single-use: the same ticket cannot reconnect.
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/console?ticket="+ticket,
		"http://localhost:3000"); code != http.StatusUnauthorized {
		t.Fatalf("ticket reuse: %d, want 401", code)
	}
	// No ticket at all.
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/console",
		"http://localhost:3000"); code != http.StatusUnauthorized {
		t.Fatalf("console without ticket: %d, want 401", code)
	}
}

func TestWSSessionTokenInURLRejected(t *testing.T) {
	_, h, base, token, srv1, _ := wsTicketSetup(t)
	// The old ?token=<session> pattern is rejected on both sockets,
	// even with an allowed Origin and a valid session token.
	for _, path := range []string{
		"/api/v1/apps/" + srv1 + "/console?token=" + token,
		"/api/v1/apps/" + srv1 + "/terminal?token=" + token,
		"/api/v1/servers/" + srv1 + "/console?token=" + token,
	} {
		if code := dialWS(t, base, path, "http://localhost:3000"); code != http.StatusUnauthorized {
			t.Fatalf("%s: %d, want 401", path, code)
		}
	}
	// A session token smuggled as a ticket is not a ticket either.
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/console?ticket="+token,
		"http://localhost:3000"); code != http.StatusUnauthorized {
		t.Fatalf("session token as ticket: %d, want 401", code)
	}
	_ = h
}

func TestWSOriginAllowlist(t *testing.T) {
	_, h, base, token, srv1, _ := wsTicketSetup(t)
	ticket := issueTicket(t, h, token, "console", srv1)
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/console?ticket="+ticket,
		"https://evil.example.com"); code != http.StatusForbidden {
		t.Fatalf("disallowed origin: %d, want 403", code)
	}
	// The rejected origin did not burn the ticket.
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/console?ticket="+ticket,
		"http://localhost:3000"); code != http.StatusSwitchingProtocols {
		t.Fatalf("allowed origin after 403: %d, want 101", code)
	}
	// The panel's own public origin (PANEL_PUBLIC_URL) is allowed too.
	ticket = issueTicket(t, h, token, "console", srv1)
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/console?ticket="+ticket,
		"https://zone.example.com"); code != http.StatusSwitchingProtocols {
		t.Fatalf("panel origin: %d, want 101", code)
	}
	// Agent socket stays origin-agnostic: a foreign Origin reaches the
	// token check (401 for a missing token), never an origin 403.
	if code := dialWS(t, base, "/api/v1/agent/ws",
		"https://evil.example.com"); code != http.StatusUnauthorized {
		t.Fatalf("agent ws foreign origin: %d, want 401 (token check)", code)
	}
}

func TestWSTicketBindingAndExpiry(t *testing.T) {
	s, h, base, token, srv1, srv2 := wsTicketSetup(t)

	// Wrong purpose: a console ticket cannot open a terminal.
	ticket := issueTicket(t, h, token, "console", srv1)
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/terminal?ticket="+ticket,
		"http://localhost:3000"); code != http.StatusUnauthorized {
		t.Fatalf("console ticket on terminal: %d, want 401", code)
	}
	// Wrong server: a ticket for srv1 cannot open srv2's console.
	ticket = issueTicket(t, h, token, "console", srv1)
	if code := dialWS(t, base, "/api/v1/apps/"+srv2+"/console?ticket="+ticket,
		"http://localhost:3000"); code != http.StatusUnauthorized {
		t.Fatalf("ticket for other server: %d, want 401", code)
	}
	// Terminal ticket + allowed origin passes auth; with no agent online
	// the handler then reports 503 (proving the auth stage passed).
	ticket = issueTicket(t, h, token, "terminal", srv1)
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/terminal?ticket="+ticket,
		"http://localhost:3000"); code != http.StatusServiceUnavailable {
		t.Fatalf("terminal ticket, agent offline: %d, want 503", code)
	}
	// Expired ticket is rejected (backdate the stored entry).
	ticket = issueTicket(t, h, token, "console", srv1)
	s.wsTicketsMu.Lock()
	entry := s.wsTickets[auth.HashToken(ticket)]
	entry.expiresAt = time.Now().UTC().Add(-time.Second)
	s.wsTickets[auth.HashToken(ticket)] = entry
	s.wsTicketsMu.Unlock()
	if code := dialWS(t, base, "/api/v1/apps/"+srv1+"/console?ticket="+ticket,
		"http://localhost:3000"); code != http.StatusUnauthorized {
		t.Fatalf("expired ticket: %d, want 401", code)
	}
}

func TestAllowedOriginsParsing(t *testing.T) {
	cfg := config.Config{
		WebOrigin:      "https://a.example.com/, https://b.example.com,not-a-url,ftp://c.example.com",
		PanelPublicURL: "https://a.example.com",
	}
	got := cfg.AllowedOrigins()
	want := []string{"https://a.example.com", "https://b.example.com"}
	if len(got) != len(want) {
		t.Fatalf("AllowedOrigins = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("AllowedOrigins = %v, want %v", got, want)
		}
	}
	if got := (config.Config{}).AllowedOrigins(); len(got) != 0 {
		t.Fatalf("empty config origins = %v, want none (same-host fallback)", got)
	}
}
