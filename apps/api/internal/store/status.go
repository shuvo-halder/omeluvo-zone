package store

import (
	"sort"
	"time"
)

// StatusCheck is one periodic self-check sample for the public status
// page (migration 0013). Counts are internal only; the public API never
// exposes node counts/names/IPs.
type StatusCheck struct {
	ID               string
	CheckedAt        time.Time
	APIOK            bool
	DBOK             bool
	AgentOnlineCount int
	NodesTotal       int
	LatencyMS        int
}

// Up reports whether the platform itself was reachable (agent-channel
// degradation does not count as downtime).
func (c StatusCheck) Up() bool { return c.APIOK && c.DBOK }

func (s *MemoryStore) RecordStatusCheck(c StatusCheck) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusChecks = append(s.statusChecks, c)
	return nil
}

func (s *MemoryStore) ListStatusChecks(since time.Time) []StatusCheck {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []StatusCheck{}
	for _, c := range s.statusChecks {
		if !c.CheckedAt.Before(since) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CheckedAt.Before(out[j].CheckedAt) })
	return out
}

func (s *MemoryStore) PruneStatusChecks(before time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.statusChecks[:0]
	for _, c := range s.statusChecks {
		if !c.CheckedAt.Before(before) {
			kept = append(kept, c)
		}
	}
	s.statusChecks = kept
}
