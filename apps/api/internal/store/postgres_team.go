package store

// PostgreSQL team members/invites (audit #11). Limit checks run inside a
// transaction that locks the owner row, mirroring RegisterNodeFromJoinToken,
// so concurrent invites/accepts cannot race past subuser_limit.

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

const teamMemberCols = `tm.id::text,tm.owner_id::text,tm.user_id::text,u.email::text,u.name,tm.role,tm.created_at,tm.updated_at`
const teamMemberJoin = `FROM team_members tm JOIN users u ON u.id=tm.user_id`

func scanTeamMember(row interface{ Scan(...any) error }) (TeamMember, error) {
	var m TeamMember
	err := row.Scan(&m.ID, &m.OwnerID, &m.UserID, &m.Email, &m.Name, &m.Role, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

func (s *PostgresStore) CreateTeamInvite(inv TeamInvite, limit int, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	var ownerID string
	if err := tx.QueryRow(`SELECT id::text FROM users WHERE id=$1 FOR UPDATE`, inv.OwnerID).Scan(&ownerID); err != nil {
		return err
	}
	var dup bool
	if err := tx.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM team_members tm JOIN users u ON u.id=tm.user_id
		 WHERE tm.owner_id=$1 AND lower(u.email::text)=lower($2)
		UNION ALL
		SELECT 1 FROM team_invites
		 WHERE owner_id=$1 AND accepted_at IS NULL AND expires_at>$3 AND lower(email)=lower($2))`,
		inv.OwnerID, inv.Email, now).Scan(&dup); err != nil {
		return err
	}
	if dup {
		return ErrTeamMemberExists
	}
	var count int
	if err := tx.QueryRow(`SELECT
		(SELECT count(*) FROM team_members WHERE owner_id=$1) +
		(SELECT count(*) FROM team_invites WHERE owner_id=$1 AND accepted_at IS NULL AND expires_at>$2)`,
		inv.OwnerID, now).Scan(&count); err != nil {
		return err
	}
	if count >= limit {
		return ErrTeamLimitExceeded
	}
	if _, err := tx.Exec(`INSERT INTO team_invites(id,owner_id,email,role,token_hash,invited_by,expires_at,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		inv.ID, inv.OwnerID, strings.ToLower(inv.Email), inv.Role, inv.TokenHash,
		nullUUID(inv.InvitedBy), inv.ExpiresAt, inv.CreatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) ListTeamMembers(ownerID string) []TeamMember {
	rows, err := s.db.Query(`SELECT `+teamMemberCols+` `+teamMemberJoin+`
		WHERE tm.owner_id=$1 ORDER BY tm.created_at`, ownerID)
	if err != nil {
		s.logErr("ListTeamMembers", err)
		return nil
	}
	defer rows.Close()
	out := []TeamMember{}
	for rows.Next() {
		if m, err := scanTeamMember(rows); err == nil {
			out = append(out, m)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListTeamMembers", err)
	}
	return out
}

func (s *PostgresStore) ListTeamInvites(ownerID string, now time.Time) []TeamInvite {
	rows, err := s.db.Query(`SELECT id::text,owner_id::text,email,role,token_hash,
		COALESCE(invited_by::text,''),expires_at,accepted_at,created_at
		FROM team_invites WHERE owner_id=$1 AND accepted_at IS NULL AND expires_at>$2
		ORDER BY created_at`, ownerID, now)
	if err != nil {
		s.logErr("ListTeamInvites", err)
		return nil
	}
	defer rows.Close()
	out := []TeamInvite{}
	for rows.Next() {
		var inv TeamInvite
		var accepted sql.NullTime
		if err := rows.Scan(&inv.ID, &inv.OwnerID, &inv.Email, &inv.Role, &inv.TokenHash,
			&inv.InvitedBy, &inv.ExpiresAt, &accepted, &inv.CreatedAt); err == nil {
			if accepted.Valid {
				inv.AcceptedAt = &accepted.Time
			}
			out = append(out, inv)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListTeamInvites", err)
	}
	return out
}

func (s *PostgresStore) DeleteTeamInvite(ownerID, inviteID string) error {
	res, err := s.db.Exec(`DELETE FROM team_invites WHERE id=$1 AND owner_id=$2 AND accepted_at IS NULL`, inviteID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) TeamMemberFor(ownerID, userID string) (TeamMember, bool) {
	m, err := scanTeamMember(s.db.QueryRow(`SELECT `+teamMemberCols+` `+teamMemberJoin+`
		WHERE tm.owner_id=$1 AND tm.user_id=$2`, ownerID, userID))
	if err != nil {
		s.logErr("TeamMemberFor", err)
		return TeamMember{}, false
	}
	return m, true
}

func (s *PostgresStore) TeamMemberships(userID string) []TeamMember {
	rows, err := s.db.Query(`SELECT `+teamMemberCols+` `+teamMemberJoin+`
		WHERE tm.user_id=$1 ORDER BY tm.created_at`, userID)
	if err != nil {
		s.logErr("TeamMemberships", err)
		return nil
	}
	defer rows.Close()
	out := []TeamMember{}
	for rows.Next() {
		if m, err := scanTeamMember(rows); err == nil {
			out = append(out, m)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("TeamMemberships", err)
	}
	return out
}

func (s *PostgresStore) CountTeamMembers(ownerID string) int {
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM team_members WHERE owner_id=$1`, ownerID).Scan(&n); err != nil {
		s.logErr("CountTeamMembers", err)
		return 0
	}
	return n
}

func (s *PostgresStore) UpdateTeamMemberRole(ownerID, memberID, role string) (TeamMember, error) {
	res, err := s.db.Exec(`UPDATE team_members SET role=$3,updated_at=now()
		WHERE id=$1 AND owner_id=$2`, memberID, ownerID, role)
	if err != nil {
		return TeamMember{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return TeamMember{}, ErrNotFound
	}
	m, err := scanTeamMember(s.db.QueryRow(`SELECT `+teamMemberCols+` `+teamMemberJoin+`
		WHERE tm.id=$1`, memberID))
	return m, err
}

func (s *PostgresStore) DeleteTeamMember(ownerID, memberID string) error {
	res, err := s.db.Exec(`DELETE FROM team_members WHERE id=$1 AND owner_id=$2`, memberID, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) AcceptTeamInvite(tokenHash string, user User, limit int, now time.Time, memberID string) (TeamMember, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return TeamMember{}, err
	}
	defer tx.Rollback() //nolint:errcheck
	var inv TeamInvite
	var accepted sql.NullTime
	err = tx.QueryRow(`SELECT id::text,owner_id::text,email,role,expires_at,accepted_at,created_at
		FROM team_invites WHERE token_hash=$1 FOR UPDATE`, tokenHash).
		Scan(&inv.ID, &inv.OwnerID, &inv.Email, &inv.Role, &inv.ExpiresAt, &accepted, &inv.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TeamMember{}, ErrInvalidTeamInvite
	}
	if err != nil {
		return TeamMember{}, err
	}
	if accepted.Valid || !now.Before(inv.ExpiresAt) ||
		!strings.EqualFold(inv.Email, user.Email) || inv.OwnerID == user.ID {
		return TeamMember{}, ErrInvalidTeamInvite
	}
	// Serialize against concurrent invites/accepts for this owner.
	var ownerID string
	if err := tx.QueryRow(`SELECT id::text FROM users WHERE id=$1 FOR UPDATE`, inv.OwnerID).Scan(&ownerID); err != nil {
		return TeamMember{}, err
	}
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM team_members WHERE owner_id=$1 AND user_id=$2)`,
		inv.OwnerID, user.ID).Scan(&exists); err != nil {
		return TeamMember{}, err
	}
	if exists {
		return TeamMember{}, ErrTeamMemberExists
	}
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM team_members WHERE owner_id=$1`, inv.OwnerID).Scan(&count); err != nil {
		return TeamMember{}, err
	}
	if count >= limit {
		return TeamMember{}, ErrTeamLimitExceeded // token not burned
	}
	if _, err := tx.Exec(`INSERT INTO team_members(id,owner_id,user_id,role,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,$5)`, memberID, inv.OwnerID, user.ID, inv.Role, now); err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "unique") {
			return TeamMember{}, ErrTeamMemberExists
		}
		return TeamMember{}, err
	}
	if _, err := tx.Exec(`UPDATE team_invites SET accepted_at=$2 WHERE id=$1`, inv.ID, now); err != nil {
		return TeamMember{}, err
	}
	if err := tx.Commit(); err != nil {
		return TeamMember{}, err
	}
	return TeamMember{
		ID: memberID, OwnerID: inv.OwnerID, UserID: user.ID,
		Email: strings.ToLower(user.Email), Name: user.Name, Role: inv.Role,
		CreatedAt: now, UpdatedAt: now,
	}, nil
}

func (s *PostgresStore) TeamInviteOwner(tokenHash string) (string, bool) {
	var ownerID string
	err := s.db.QueryRow(`SELECT owner_id::text FROM team_invites WHERE token_hash=$1`, tokenHash).Scan(&ownerID)
	if err != nil {
		s.logErr("TeamInviteOwner", err)
		return "", false
	}
	return ownerID, true
}
