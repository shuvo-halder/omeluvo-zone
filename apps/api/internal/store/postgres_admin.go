package store

// Superadmin full-control store operations (Postgres implementation).
// User deletion relies on ON DELETE CASCADE foreign keys for
// account-scoped rows (sessions, subscriptions, invoices, payments,
// tickets, team rows, API keys, webhooks, auth tokens); audit rows
// keep actor_id SET NULL. The HTTP layer refuses deletion while the
// user owns nodes/apps, so the servers.node_id RESTRICT FK and
// running workloads are never hit silently.

import "time"

func (s *PostgresStore) SetUserRole(userID, role string) error {
	res, err := s.db.Exec(`UPDATE users SET role=$2,updated_at=now() WHERE id=$1`, userID, role)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) SetUserEmailVerified(userID string, now time.Time) error {
	res, err := s.db.Exec(
		`UPDATE users SET email_verified_at=COALESCE(email_verified_at,$2),updated_at=now() WHERE id=$1`,
		userID, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteUser(userID string) error {
	res, err := s.db.Exec(`DELETE FROM users WHERE id=$1`, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteNode(nodeID string) error {
	// Domains cascade from nodes; servers RESTRICT — caller checks.
	res, err := s.db.Exec(`DELETE FROM nodes WHERE id=$1`, nodeID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
