package httpapi

import (
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func statusTestServer(t *testing.T) (*Server, *store.MemoryStore, http.Handler) {
	t.Helper()
	cfg := config.Config{
		Port: "8080", WebOrigin: "http://localhost:3000",
		SessionTTL: time.Hour, JoinTokenTTL: 30 * time.Minute,
		PanelPublicURL: "http://localhost:8080",
	}
	st := store.NewMemoryStore()
	srv := New(cfg, st, log.New(io.Discard, "", 0))
	return srv, st, srv.Handler()
}

func TestStatusComputation(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	mk := func(at time.Time, api, db bool, online, total int) store.StatusCheck {
		return store.StatusCheck{ID: auth.NewID(), CheckedAt: at, APIOK: api, DBOK: db,
			AgentOnlineCount: online, NodesTotal: total}
	}
	checks := []store.StatusCheck{
		mk(now.Add(-time.Hour), true, true, 1, 1),
		mk(now.Add(-2*time.Hour), true, true, 0, 2),  // degraded, still up
		mk(now.Add(-3*time.Hour), true, false, 0, 2), // down
		mk(now.Add(-48*time.Hour), true, true, 1, 1),
	}
	if got := checkStatus(checks[0]); got != "operational" {
		t.Fatalf("operational: %s", got)
	}
	if got := checkStatus(checks[1]); got != "degraded" {
		t.Fatalf("degraded: %s", got)
	}
	if got := checkStatus(checks[2]); got != "down" {
		t.Fatalf("down: %s", got)
	}
	if pct := uptimePct(checks, now.Add(-24*time.Hour)); pct == nil || *pct != 66.67 {
		t.Fatalf("24h uptime: %v", pct)
	}
	if pct := uptimePct(checks, now.Add(-30*24*time.Hour)); pct == nil || *pct != 75 {
		t.Fatalf("30d uptime: %v", pct)
	}
	if pct := uptimePct(nil, now); pct != nil {
		t.Fatalf("empty uptime should be nil: %v", pct)
	}
	hist := statusHistory(checks, now, 90)
	if len(hist) != 90 || hist[89].Date != "2026-12-23" || hist[89].WorstStatus != "down" {
		t.Fatalf("history tail: %+v", hist[89])
	}
	if hist[0].WorstStatus != "unknown" || hist[0].UptimePct != nil {
		t.Fatalf("history head should be unknown: %+v", hist[0])
	}
}

func TestPublicStatusEndpointNoAuthNoSensitive(t *testing.T) {
	srv, st, h := statusTestServer(t)
	now := time.Now().UTC()
	for i := 0; i < 4; i++ {
		_ = st.RecordStatusCheck(store.StatusCheck{
			ID: auth.NewID(), CheckedAt: now.Add(-time.Duration(i) * time.Hour),
			APIOK: true, DBOK: i != 3, NodesTotal: 3, AgentOnlineCount: 2,
		})
	}
	_ = srv
	code, body := doJSON(t, h, "GET", "/api/v1/status", "", nil)
	if code != http.StatusOK {
		t.Fatalf("status: %d %v", code, body)
	}
	if body["status"] != "operational" {
		t.Fatalf("overall: %v", body["status"])
	}
	if pct, _ := body["uptime_24h_pct"].(float64); pct != 75 {
		t.Fatalf("uptime_24h_pct: %v", body["uptime_24h_pct"])
	}
	hist, _ := body["history"].([]any)
	if len(hist) != 90 {
		t.Fatalf("history len %d", len(hist))
	}
	raw := strings.ToLower(body["checked_at"].(string))
	_ = raw
	for _, forbidden := range []string{"nodes_total", "agent_online_count", "public_ip", "hostname", "owner"} {
		if _, ok := body[forbidden]; ok {
			t.Fatalf("sensitive field %q exposed", forbidden)
		}
		if comp, _ := body["components"].(map[string]any); comp != nil {
			if _, ok := comp[forbidden]; ok {
				t.Fatalf("sensitive component field %q exposed", forbidden)
			}
		}
	}
}

func TestIncidentAdminAuthzAndPublicVisibility(t *testing.T) {
	_, st, h := statusTestServer(t)
	userToken, _ := registerUser(t, h, "plain-status@example.com")
	code, _ := doJSON(t, h, "POST", "/api/v1/admin/announcements", userToken, map[string]any{
		"title": "Outage", "body": "investigating", "kind": "incident", "status": "investigating",
	})
	if code != http.StatusForbidden {
		t.Fatalf("non-admin incident create: %d", code)
	}
	makeAdmin(t, st, "boss-status@example.com")
	adminToken := login(t, h, "boss-status@example.com")
	code, body := doJSON(t, h, "POST", "/api/v1/admin/announcements", adminToken, map[string]any{
		"title": "API latency", "body": "Looking into it.", "kind": "incident", "status": "investigating",
	})
	if code != http.StatusCreated {
		t.Fatalf("admin incident create: %d %v", code, body)
	}
	ann, _ := body["announcement"].(map[string]any)
	if ann["kind"] != "incident" || ann["status"] != "investigating" {
		t.Fatalf("incident fields: %v", ann)
	}
	// Bad kind/status rejected.
	code, _ = doJSON(t, h, "POST", "/api/v1/admin/announcements", adminToken, map[string]any{
		"title": "X", "kind": "incident", "status": "banana",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("bad status: %d", code)
	}
	// Public status shows degraded + the incident, no auth needed.
	code, body = doJSON(t, h, "GET", "/api/v1/status", "", nil)
	if code != http.StatusOK || body["status"] != "degraded" {
		t.Fatalf("public degraded: %d %v", code, body["status"])
	}
	incidents, _ := body["incidents"].([]any)
	if len(incidents) != 1 {
		t.Fatalf("incidents: %v", body["incidents"])
	}
	// Resolve it -> back to operational, still listed as recent.
	id, _ := ann["id"].(string)
	code, _ = doJSON(t, h, "PUT", "/api/v1/admin/announcements/"+id, adminToken, map[string]any{
		"title": "API latency", "body": "Fixed.", "status": "resolved",
	})
	if code != http.StatusOK {
		t.Fatalf("resolve: %d", code)
	}
	code, body = doJSON(t, h, "GET", "/api/v1/status", "", nil)
	if body["status"] != "operational" {
		t.Fatalf("after resolve: %v", body["status"])
	}
	if incidents, _ := body["incidents"].([]any); len(incidents) != 1 {
		t.Fatalf("resolved incident should stay listed: %v", body["incidents"])
	}
}

func TestStatusTickRecordsAndPrunes(t *testing.T) {
	srv, st, _ := statusTestServer(t)
	now := time.Now().UTC()
	_ = st.RecordStatusCheck(store.StatusCheck{
		ID: auth.NewID(), CheckedAt: now.Add(-100 * 24 * time.Hour), APIOK: true, DBOK: true,
	})
	srv.statusTick(now)
	checks := st.ListStatusChecks(now.Add(-200 * 24 * time.Hour))
	if len(checks) != 1 || !checks[0].CheckedAt.Equal(now) {
		t.Fatalf("tick should record one fresh check and prune old: %+v", checks)
	}
	srv.statusTick(now.Add(time.Minute)) // inside interval: no new sample
	if got := len(st.ListStatusChecks(now.Add(-time.Hour))); got != 1 {
		t.Fatalf("interval guard: %d checks", got)
	}
}

// Audit #79: the public status body is cached 30s single-flight —
// a second request inside the TTL serves the identical body even
// after the underlying data changes; after expiry it recomputes.
func TestPublicStatusCacheSingleFlight(t *testing.T) {
	srv, st, h := statusTestServer(t)
	now := time.Now().UTC()
	_ = st.RecordStatusCheck(store.StatusCheck{
		ID: auth.NewID(), CheckedAt: now, APIOK: true, DBOK: true,
		NodesTotal: 1, AgentOnlineCount: 1,
	})
	_, first := doJSON(t, h, "GET", "/api/v1/status", "", nil)
	if first["status"] != "operational" {
		t.Fatalf("first status: %v", first)
	}
	// New incident would degrade the live computation...
	_ = st.CreateAnnouncement(store.Announcement{
		ID: auth.NewID(), Title: "Outage", Body: "x", Kind: "incident",
		Status: "investigating", Active: true, CreatedAt: now, UpdatedAt: now,
	})
	_, second := doJSON(t, h, "GET", "/api/v1/status", "", nil)
	if second["status"] != "operational" || second["checked_at"] != first["checked_at"] {
		t.Fatalf("cached response not served: %v vs %v", second["status"], first["status"])
	}
	// ...until the cache expires.
	cache := srv.statusCache()
	cache.mu.Lock()
	cache.at = time.Now().Add(-statusCacheTTL - time.Second)
	cache.mu.Unlock()
	_, third := doJSON(t, h, "GET", "/api/v1/status", "", nil)
	if third["status"] != "degraded" {
		t.Fatalf("after cache expiry: %v, want degraded", third["status"])
	}
}
