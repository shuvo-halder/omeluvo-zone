package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Phase 5 PostgresStore: account security, sessions, auth tokens, secret
// rotation, agent certificates (migration 0006).

func (s *PostgresStore) UpdateUserSecurity(u User) error {
	recoveryJSON, _ := json.Marshal(u.RecoveryCodeHashes)
	if u.RecoveryCodeHashes == nil {
		recoveryJSON = []byte("[]")
	}
	res, err := s.db.Exec(`UPDATE users SET email_verified_at=$2,totp_secret=NULLIF($3,''),
		totp_enabled=$4,recovery_code_hashes=$5,updated_at=now() WHERE id=$1`,
		u.ID, u.EmailVerifiedAt, u.TOTPSecret, u.TOTPEnabled, recoveryJSON)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListSessionsByUser(userID string) []Session {
	rows, err := s.db.Query(`SELECT id::text,user_id::text,token_hash,created_at,expires_at,revoked_at,
		COALESCE(host(ip),''),user_agent
		FROM sessions WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		s.logErr("ListSessionsByUser", err)
		return nil
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		var sess Session
		var revokedAt sql.NullTime
		if err := rows.Scan(&sess.ID, &sess.UserID, &sess.TokenHash, &sess.CreatedAt,
			&sess.ExpiresAt, &revokedAt, &sess.IP, &sess.UserAgent); err == nil {
			sess.Revoked = revokedAt.Valid
			out = append(out, sess)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListSessionsByUser", err)
	}
	return out
}

func (s *PostgresStore) RevokeSessionByID(userID, sessionID string) error {
	res, err := s.db.Exec(`UPDATE sessions SET revoked_at=now()
		WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, sessionID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateAuthToken(t AuthToken) error {
	_, err := s.db.Exec(`INSERT INTO auth_tokens(id,user_id,kind,token_hash,expires_at,created_at)
		VALUES($1,$2,$3,$4,$5,$6)`, t.ID, t.UserID, t.Kind, t.TokenHash, t.ExpiresAt, t.CreatedAt)
	return err
}

func (s *PostgresStore) ConsumeAuthToken(kind, tokenHash string, now time.Time) (AuthToken, error) {
	var t AuthToken
	err := s.db.QueryRow(`UPDATE auth_tokens SET used_at=$3
		WHERE kind=$1 AND token_hash=$2 AND used_at IS NULL AND expires_at>$3
		RETURNING id::text,user_id::text,kind,token_hash,expires_at,used_at,created_at`,
		kind, tokenHash, now).Scan(&t.ID, &t.UserID, &t.Kind, &t.TokenHash, &t.ExpiresAt, &t.UsedAt, &t.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AuthToken{}, ErrNotFound
		}
		return AuthToken{}, err
	}
	return t, nil
}

func (s *PostgresStore) UpdateServerSecrets(serverID string, secrets map[string]string) error {
	secretsJSON, _ := json.Marshal(secrets)
	if secrets == nil {
		secretsJSON = []byte("{}")
	}
	res, err := s.db.Exec(`UPDATE servers SET secrets=$2,updated_at=now() WHERE id=$1`, serverID, secretsJSON)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) UpdateNodeCert(nodeID, serial string, expiresAt time.Time) error {
	res, err := s.db.Exec(`UPDATE nodes SET cert_serial=$2,cert_expires_at=$3,updated_at=now() WHERE id=$1`,
		nodeID, serial, expiresAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) PeekAuthToken(kind, tokenHash string, now time.Time) (AuthToken, error) {
	var t AuthToken
	err := s.db.QueryRow(`SELECT id::text,user_id::text,kind,token_hash,expires_at,used_at,created_at
		FROM auth_tokens
		WHERE kind=$1 AND token_hash=$2 AND used_at IS NULL AND expires_at>$3`,
		kind, tokenHash, now).Scan(&t.ID, &t.UserID, &t.Kind, &t.TokenHash, &t.ExpiresAt, &t.UsedAt, &t.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AuthToken{}, ErrNotFound
		}
		return AuthToken{}, err
	}
	return t, nil
}

func (s *PostgresStore) InvalidateAuthTokens(userID, kind string, now time.Time) error {
	_, err := s.db.Exec(`UPDATE auth_tokens SET used_at=$3
		WHERE user_id=$1 AND kind=$2 AND used_at IS NULL`, userID, kind, now)
	return err
}

func (s *PostgresStore) UpdateUserPassword(userID, passwordHash string) error {
	res, err := s.db.Exec(`UPDATE users SET password_hash=$2,updated_at=now() WHERE id=$1`,
		userID, passwordHash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) RevokeAllSessions(userID, exceptTokenHash string) error {
	_, err := s.db.Exec(`UPDATE sessions SET revoked_at=now()
		WHERE user_id=$1 AND revoked_at IS NULL AND token_hash<>$2`,
		userID, exceptTokenHash)
	return err
}

// UpdateNodeAgentToken: see Store interface. Empty hash stores NULL
// (revoked); the node is marked offline either way.
func (s *PostgresStore) UpdateNodeAgentToken(nodeID, tokenHash string) error {
	res, err := s.db.Exec(`UPDATE nodes SET agent_token_hash=NULLIF($2,''),status='offline',updated_at=now() WHERE id=$1`,
		nodeID, tokenHash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Ping checks the database connection (deep /healthz).
func (s *PostgresStore) Ping() error { return s.db.Ping() }

func (s *PostgresStore) UpdateUserName(userID, name string) error {
	res, err := s.db.Exec(`UPDATE users SET name=$2,updated_at=now() WHERE id=$1`, userID, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ClaimTOTPStep: see Store interface. The conditional UPDATE is atomic,
// so concurrent logins with the same code cannot both claim the step.
func (s *PostgresStore) ClaimTOTPStep(userID string, step int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE users SET totp_last_used_step=$2,updated_at=now()
		WHERE id=$1 AND totp_last_used_step<$2`, userID, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
