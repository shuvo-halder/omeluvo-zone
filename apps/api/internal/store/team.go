package store

// Team members / subusers (audit #11).
//
// Single-owner-account model: every node/app still belongs to exactly one
// owner account. A team member is another panel account granted a role
// (admin/member/viewer) over ALL of the owner's VPS/apps. There is no
// per-app scoping in v1 and no ownership transfer.
//
// Plan subuser_limit counts members + pending (unexpired, unaccepted)
// invites at invite time, and members at accept time. On downgrade
// existing members are kept (no data loss / no silent lockout); new
// invites and pending-invite accepts are refused until the member count
// is back under the limit.

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// Team roles. "owner" is implicit (the account that owns the resources)
// and is never stored on a team_members row.
const (
	TeamRoleOwner  = "owner"
	TeamRoleAdmin  = "admin"
	TeamRoleMember = "member"
	TeamRoleViewer = "viewer"
)

var (
	// ErrTeamLimitExceeded: owner's plan subuser_limit reached.
	ErrTeamLimitExceeded = errors.New("team subuser limit exceeded")
	// ErrTeamMemberExists: already a member, or a pending invite exists.
	ErrTeamMemberExists = errors.New("team member or pending invite already exists")
	// ErrInvalidTeamInvite: unknown / expired / used / wrong-email token.
	ErrInvalidTeamInvite = errors.New("invalid team invite")
)

// ValidTeamRole reports whether role can be granted to a team member.
func ValidTeamRole(role string) bool {
	return role == TeamRoleAdmin || role == TeamRoleMember || role == TeamRoleViewer
}

// TeamMember is one account's role on another (owner) account.
type TeamMember struct {
	ID        string
	OwnerID   string
	UserID    string
	Email     string // member account email (denormalized for display)
	Name      string
	Role      string // admin | member | viewer
	CreatedAt time.Time
	UpdatedAt time.Time
}

// TeamInvite is a pending invitation. Only the token hash is stored.
type TeamInvite struct {
	ID         string
	OwnerID    string
	Email      string // invitee email, lowercased; must match at accept
	Role       string
	TokenHash  string
	InvitedBy  string // actor user ID (owner or team admin)
	ExpiresAt  time.Time
	AcceptedAt *time.Time
	CreatedAt  time.Time
}

// --- MemoryStore ------------------------------------------------------------

func (s *MemoryStore) teamMapsLocked() {
	if s.teamMembersByID == nil {
		s.teamMembersByID = map[string]TeamMember{}
	}
	if s.teamInvitesByID == nil {
		s.teamInvitesByID = map[string]TeamInvite{}
	}
}

func (s *MemoryStore) countTeamLocked(ownerID string, now time.Time, includePending bool) int {
	n := 0
	for _, m := range s.teamMembersByID {
		if m.OwnerID == ownerID {
			n++
		}
	}
	if includePending {
		for _, inv := range s.teamInvitesByID {
			if inv.OwnerID == ownerID && inv.AcceptedAt == nil && now.Before(inv.ExpiresAt) {
				n++
			}
		}
	}
	return n
}

// CreateTeamInvite inserts a pending invite atomically with the plan
// limit check (members + pending invites) and duplicate checks.
func (s *MemoryStore) CreateTeamInvite(inv TeamInvite, limit int, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.teamMapsLocked()
	inv.Email = strings.ToLower(strings.TrimSpace(inv.Email))
	for _, m := range s.teamMembersByID {
		if m.OwnerID == inv.OwnerID && strings.EqualFold(m.Email, inv.Email) {
			return ErrTeamMemberExists
		}
	}
	for _, existing := range s.teamInvitesByID {
		if existing.OwnerID == inv.OwnerID && existing.AcceptedAt == nil &&
			now.Before(existing.ExpiresAt) && strings.EqualFold(existing.Email, inv.Email) {
			return ErrTeamMemberExists
		}
	}
	if s.countTeamLocked(inv.OwnerID, now, true) >= limit {
		return ErrTeamLimitExceeded
	}
	s.teamInvitesByID[inv.ID] = inv
	return nil
}

func (s *MemoryStore) ListTeamMembers(ownerID string) []TeamMember {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []TeamMember{}
	for _, m := range s.teamMembersByID {
		if m.OwnerID == ownerID {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// ListTeamInvites returns pending (unaccepted, unexpired) invites only.
func (s *MemoryStore) ListTeamInvites(ownerID string, now time.Time) []TeamInvite {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []TeamInvite{}
	for _, inv := range s.teamInvitesByID {
		if inv.OwnerID == ownerID && inv.AcceptedAt == nil && now.Before(inv.ExpiresAt) {
			out = append(out, inv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) DeleteTeamInvite(ownerID, inviteID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.teamMapsLocked()
	inv, ok := s.teamInvitesByID[inviteID]
	if !ok || inv.OwnerID != ownerID || inv.AcceptedAt != nil {
		return ErrNotFound
	}
	delete(s.teamInvitesByID, inviteID)
	return nil
}

func (s *MemoryStore) TeamMemberFor(ownerID, userID string) (TeamMember, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, m := range s.teamMembersByID {
		if m.OwnerID == ownerID && m.UserID == userID {
			return m, true
		}
	}
	return TeamMember{}, false
}

// TeamMemberships lists every owner account userID is a member of.
func (s *MemoryStore) TeamMemberships(userID string) []TeamMember {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []TeamMember{}
	for _, m := range s.teamMembersByID {
		if m.UserID == userID {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) CountTeamMembers(ownerID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.countTeamLocked(ownerID, time.Now().UTC(), false)
}

func (s *MemoryStore) UpdateTeamMemberRole(ownerID, memberID, role string) (TeamMember, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.teamMapsLocked()
	m, ok := s.teamMembersByID[memberID]
	if !ok || m.OwnerID != ownerID {
		return TeamMember{}, ErrNotFound
	}
	m.Role = role
	m.UpdatedAt = time.Now().UTC()
	s.teamMembersByID[memberID] = m
	return m, nil
}

func (s *MemoryStore) DeleteTeamMember(ownerID, memberID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.teamMapsLocked()
	m, ok := s.teamMembersByID[memberID]
	if !ok || m.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(s.teamMembersByID, memberID)
	return nil
}

// AcceptTeamInvite atomically validates the token (exists, unused,
// unexpired, invitee email == accepting account email), re-checks the
// owner's current subuser limit against member count, creates the
// membership and burns the token. Limit/exists failures do NOT burn it,
// so the same link works after an upgrade or a member removal.
func (s *MemoryStore) AcceptTeamInvite(tokenHash string, user User, limit int, now time.Time, memberID string) (TeamMember, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.teamMapsLocked()
	var inv TeamInvite
	found := false
	for _, candidate := range s.teamInvitesByID {
		if candidate.TokenHash == tokenHash {
			inv, found = candidate, true
			break
		}
	}
	if !found || inv.AcceptedAt != nil || !now.Before(inv.ExpiresAt) ||
		!strings.EqualFold(inv.Email, user.Email) || inv.OwnerID == user.ID {
		return TeamMember{}, ErrInvalidTeamInvite
	}
	for _, m := range s.teamMembersByID {
		if m.OwnerID == inv.OwnerID && m.UserID == user.ID {
			return TeamMember{}, ErrTeamMemberExists
		}
	}
	if s.countTeamLocked(inv.OwnerID, now, false) >= limit {
		return TeamMember{}, ErrTeamLimitExceeded
	}
	member := TeamMember{
		ID: memberID, OwnerID: inv.OwnerID, UserID: user.ID,
		Email: strings.ToLower(user.Email), Name: user.Name, Role: inv.Role,
		CreatedAt: now, UpdatedAt: now,
	}
	s.teamMembersByID[member.ID] = member
	inv.AcceptedAt = &now
	s.teamInvitesByID[inv.ID] = inv
	return member, nil
}

// TeamInviteOwner resolves the owner of an invite by token hash.
func (s *MemoryStore) TeamInviteOwner(tokenHash string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, inv := range s.teamInvitesByID {
		if inv.TokenHash == tokenHash {
			return inv.OwnerID, true
		}
	}
	return "", false
}
