package store

import (
	"sort"
	"time"
)

// Phase 5 MemoryStore: account security, sessions, auth tokens, secret
// rotation, agent certificates. Postgres equivalents live in
// postgres_phase5.go.

func (s *MemoryStore) UpdateUserSecurity(u User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.usersByID[u.ID]
	if !ok {
		return ErrNotFound
	}
	existing.EmailVerifiedAt = u.EmailVerifiedAt
	existing.TOTPSecret = u.TOTPSecret
	existing.TOTPEnabled = u.TOTPEnabled
	existing.RecoveryCodeHashes = append([]string(nil), u.RecoveryCodeHashes...)
	s.usersByID[u.ID] = existing
	return nil
}

func (s *MemoryStore) ListSessionsByUser(userID string) []Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Session{}
	for _, sess := range s.sessions {
		if sess.UserID == userID {
			out = append(out, sess)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) RevokeSessionByID(userID, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, sess := range s.sessions {
		if sess.ID == sessionID && sess.UserID == userID {
			sess.Revoked = true
			s.sessions[hash] = sess
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemoryStore) CreateAuthToken(t AuthToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.authTokens == nil {
		s.authTokens = make(map[string]AuthToken)
	}
	s.authTokens[t.TokenHash] = t
	return nil
}

func (s *MemoryStore) ConsumeAuthToken(kind, tokenHash string, now time.Time) (AuthToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.authTokens[tokenHash]
	if !ok || t.Kind != kind || t.UsedAt != nil || !now.Before(t.ExpiresAt) {
		return AuthToken{}, ErrNotFound
	}
	used := now
	t.UsedAt = &used
	s.authTokens[tokenHash] = t
	return t, nil
}

func (s *MemoryStore) UpdateServerSecrets(serverID string, secrets map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	srv, ok := s.serversByID[serverID]
	if !ok {
		return ErrNotFound
	}
	cp := make(map[string]string, len(secrets))
	for k, v := range secrets {
		cp[k] = v
	}
	srv.Secrets = cp
	s.serversByID[serverID] = srv
	return nil
}

func (s *MemoryStore) UpdateNodeCert(nodeID, serial string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodesByID[nodeID]
	if !ok {
		return ErrNotFound
	}
	n.CertSerial = serial
	exp := expiresAt
	n.CertExpiresAt = &exp
	s.nodesByID[nodeID] = n
	return nil
}

func (s *MemoryStore) PeekAuthToken(kind, tokenHash string, now time.Time) (AuthToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.authTokens[tokenHash]
	if !ok || t.Kind != kind || t.UsedAt != nil || !now.Before(t.ExpiresAt) {
		return AuthToken{}, ErrNotFound
	}
	return t, nil
}

func (s *MemoryStore) InvalidateAuthTokens(userID, kind string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, t := range s.authTokens {
		if t.UserID == userID && t.Kind == kind && t.UsedAt == nil {
			used := now
			t.UsedAt = &used
			s.authTokens[hash] = t
		}
	}
	return nil
}

func (s *MemoryStore) UpdateUserPassword(userID, passwordHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.usersByID[userID]
	if !ok {
		return ErrNotFound
	}
	u.PasswordHash = passwordHash
	s.usersByID[userID] = u
	return nil
}

func (s *MemoryStore) RevokeAllSessions(userID, exceptTokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, sess := range s.sessions {
		if sess.UserID == userID && hash != exceptTokenHash && !sess.Revoked {
			sess.Revoked = true
			s.sessions[hash] = sess
		}
	}
	return nil
}

func (s *MemoryStore) UpdateUserName(userID, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.usersByID[userID]
	if !ok {
		return ErrNotFound
	}
	u.Name = name
	s.usersByID[userID] = u
	return nil
}

// ClaimTOTPStep: see Store interface. One lock makes check+record atomic.
func (s *MemoryStore) ClaimTOTPStep(userID string, step int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.usersByID[userID]
	if !ok {
		return false, ErrNotFound
	}
	if step <= u.TOTPLastUsedStep {
		return false, nil
	}
	u.TOTPLastUsedStep = step
	s.usersByID[userID] = u
	return true, nil
}
