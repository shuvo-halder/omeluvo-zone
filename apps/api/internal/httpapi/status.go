package httpapi

// Public status page backend: a scheduler self-check every 5 minutes
// (DB ping + agent-channel counts, kept internal), 90-day retention,
// and a no-auth GET /api/v1/status summary. Incidents/maintenance are
// announcements with kind=incident|maintenance (migration 0013).

import (
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

const (
	statusCheckInterval = 5 * time.Minute
	statusRetention     = 90 * 24 * time.Hour
)

// checkStatus classifies one sample: down when the platform itself is
// unreachable, degraded when nodes exist but no agent channel is up.
func checkStatus(c store.StatusCheck) string {
	if !c.Up() {
		return "down"
	}
	if c.NodesTotal > 0 && c.AgentOnlineCount == 0 {
		return "degraded"
	}
	return "operational"
}

func worstStatus(a, b string) string {
	rank := map[string]int{"unknown": 0, "operational": 1, "degraded": 2, "down": 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// uptimePct returns % of samples where the platform was up, or nil
// when there are no samples in the window.
func uptimePct(checks []store.StatusCheck, since time.Time) *float64 {
	total, up := 0, 0
	for _, c := range checks {
		if c.CheckedAt.Before(since) {
			continue
		}
		total++
		if c.Up() {
			up++
		}
	}
	if total == 0 {
		return nil
	}
	pct := math.Round(float64(up)/float64(total)*10000) / 100
	return &pct
}

type statusDay struct {
	Date        string   `json:"date"`
	UptimePct   *float64 `json:"uptime_pct"`
	WorstStatus string   `json:"worst_status"`
}

// statusHistory builds one entry per UTC day for the last `days` days
// (oldest first, today last). Days without samples are "unknown".
func statusHistory(checks []store.StatusCheck, now time.Time, days int) []statusDay {
	byDay := map[string][]store.StatusCheck{}
	for _, c := range checks {
		key := c.CheckedAt.UTC().Format("2006-01-02")
		byDay[key] = append(byDay[key], c)
	}
	out := make([]statusDay, 0, days)
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	for i := days - 1; i >= 0; i-- {
		day := today.AddDate(0, 0, -i)
		key := day.Format("2006-01-02")
		samples := byDay[key]
		entry := statusDay{Date: key, WorstStatus: "unknown"}
		if len(samples) > 0 {
			entry.UptimePct = uptimePct(samples, day)
			entry.WorstStatus = "operational"
			for _, c := range samples {
				entry.WorstStatus = worstStatus(entry.WorstStatus, checkStatus(c))
			}
		}
		out = append(out, entry)
	}
	return out
}

// recordStatusCheck runs one self-check and stores it. Called from the
// scheduler; also prunes samples older than the retention window.
func (s *Server) recordStatusCheck(now time.Time) {
	start := time.Now()
	dbOK := s.store.Ping() == nil
	latency := int(time.Since(start).Milliseconds())
	_, nodesTotal, _, _ := s.store.Counts()
	c := store.StatusCheck{
		ID: auth.NewID(), CheckedAt: now, APIOK: true, DBOK: dbOK,
		AgentOnlineCount: s.hub.OnlineCount(), NodesTotal: nodesTotal,
		LatencyMS: latency,
	}
	if err := s.store.RecordStatusCheck(c); err != nil {
		s.logger.Printf("status check record failed: %v", err)
	}
	s.store.PruneStatusChecks(now.Add(-statusRetention))
	s.lastStatusCheck = now
}

// statusTick records a check when the interval has elapsed.
func (s *Server) statusTick(now time.Time) {
	if s.lastStatusCheck.IsZero() || now.Sub(s.lastStatusCheck) >= statusCheckInterval {
		s.recordStatusCheck(now)
	}
}

// activeIncidents returns incident/maintenance announcements that are
// active now or resolved within the last 30 days, newest first.
func (s *Server) activeIncidents(now time.Time) []store.Announcement {
	out := []store.Announcement{}
	for _, a := range s.store.ListAnnouncements(false, now) {
		if a.Kind != "incident" && a.Kind != "maintenance" {
			continue
		}
		active := a.Active &&
			(a.StartsAt == nil || !now.Before(*a.StartsAt)) &&
			(a.EndsAt == nil || now.Before(*a.EndsAt))
		recent := a.UpdatedAt.After(now.Add(-30 * 24 * time.Hour))
		if active || (a.Status == "resolved" && recent) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

func incidentJSON(a store.Announcement) map[string]any {
	return map[string]any{
		"id": a.ID, "title": a.Title, "body": a.Body,
		"kind": a.Kind, "status": a.Status,
		"starts_at": tsPtr(a.StartsAt), "ends_at": tsPtr(a.EndsAt),
		"created_at": a.CreatedAt.UTC().Format(time.RFC3339),
		"updated_at": a.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// --- public status cache (audit #79) ---------------------------------------
//
// The unauthenticated status endpoint previously hit the DB (ping,
// counts, 90 days of checks, announcements) on every request. The
// rendered body is now cached for 30s (matching its Cache-Control)
// behind a mutex: concurrent requests single-flight on one
// computation instead of stampeding the store.

const statusCacheTTL = 30 * time.Second

type statusCache struct {
	mu   sync.Mutex
	at   time.Time
	body []byte
}

// statusCaches is keyed by *Server (one in production).
var statusCaches sync.Map // *Server -> *statusCache

func (s *Server) statusCache() *statusCache {
	c, _ := statusCaches.LoadOrStore(s, &statusCache{})
	return c.(*statusCache)
}

// invalidateStatusCache drops the cached body so an incident
// create/resolve is visible immediately, not after the TTL.
func (s *Server) invalidateStatusCache() {
	cache := s.statusCache()
	cache.mu.Lock()
	cache.body = nil
	cache.mu.Unlock()
}

// handlePublicStatus: GET /api/v1/status — no auth, no sensitive data
// (component states and uptime only; never node names/IPs/counts).
func (s *Server) handlePublicStatus(w http.ResponseWriter, r *http.Request) {
	cache := s.statusCache()
	cache.mu.Lock()
	if cache.body == nil || time.Since(cache.at) >= statusCacheTTL {
		body, err := json.Marshal(s.buildPublicStatus(time.Now().UTC()))
		if err == nil {
			cache.body = body
			cache.at = time.Now()
		}
	}
	body := cache.body
	cache.mu.Unlock()
	if body == nil { // marshal cannot fail for this payload; be safe
		writeJSON(w, http.StatusOK, s.buildPublicStatus(time.Now().UTC()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=30")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
	_, _ = w.Write([]byte("\n"))
}

func (s *Server) buildPublicStatus(now time.Time) map[string]any {
	dbOK := s.store.Ping() == nil
	_, nodesTotal, _, _ := s.store.Counts()
	live := store.StatusCheck{
		CheckedAt: now, APIOK: true, DBOK: dbOK,
		AgentOnlineCount: s.hub.OnlineCount(), NodesTotal: nodesTotal,
	}
	overall := checkStatus(live)
	incidents := s.activeIncidents(now)
	for _, a := range incidents {
		// An unresolved incident/maintenance means at least degraded.
		if a.Status != "resolved" && a.Active {
			overall = worstStatus(overall, "degraded")
		}
	}
	comp := func(ok bool, degraded bool) string {
		if !ok {
			return "down"
		}
		if degraded {
			return "degraded"
		}
		return "operational"
	}
	checks := s.store.ListStatusChecks(now.Add(-statusRetention))
	incidentList := make([]map[string]any, 0, len(incidents))
	for _, a := range incidents {
		incidentList = append(incidentList, incidentJSON(a))
	}
	return map[string]any{
		"status":     overall,
		"checked_at": now.Format(time.RFC3339),
		"components": map[string]any{
			"panel_api":     comp(true, false),
			"database":      comp(dbOK, false),
			"agent_channel": comp(true, nodesTotal > 0 && live.AgentOnlineCount == 0),
		},
		"uptime_24h_pct": uptimePct(checks, now.Add(-24*time.Hour)),
		"uptime_30d_pct": uptimePct(checks, now.Add(-30*24*time.Hour)),
		"history":        statusHistory(checks, now, 90),
		"incidents":      incidentList,
	}
}
