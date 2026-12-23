package httpapi

import (
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// handleUpdateMe updates the caller's display name (profile edit).
// Session-only: API keys are blocked from /api/v1/me writes in
// apiKeyForbiddenPath.
func (s *Server) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		writeError(w, http.StatusBadRequest, "invalid_name",
			"Name must be between 1 and 80 characters.")
		return
	}
	if err := s.store.UpdateUserName(user.ID, name); err != nil {
		writeError(w, http.StatusInternalServerError, "internal",
			"Could not update your profile.")
		return
	}
	s.audit(user.ID, "profile.update", name)
	user.Name = name
	writeJSON(w, http.StatusOK, map[string]any{"user": toUserJSON(user, false)})
}

// handleActivity returns the caller's own recent audit entries so
// customers can see what happened on their account. Only entries
// where the caller is the actor are exposed.
func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	entries := s.store.AuditEntries()
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].CreatedAt.After(entries[j].CreatedAt)
	})
	out := []map[string]any{}
	for _, e := range entries {
		if e.ActorID != user.ID {
			continue
		}
		out = append(out, map[string]any{
			"id":         e.ID,
			"action":     e.Action,
			"detail":     e.Detail,
			"created_at": e.CreatedAt.UTC().Format(time.RFC3339),
		})
		if len(out) >= 50 {
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"activity": out})
}
