package store

// PostgreSQL API keys + outbound webhooks (migration 0011).

import (
	"database/sql"
	"time"
)

const apiKeyCols = `id::text,user_id::text,name,key_hash,prefix,scopes,last_used_at,expires_at,revoked_at,created_at`

func scanAPIKey(row interface{ Scan(...any) error }) (APIKey, error) {
	var k APIKey
	var lastUsed, expires, revoked sql.NullTime
	err := row.Scan(&k.ID, &k.UserID, &k.Name, &k.KeyHash, &k.Prefix, &k.Scopes,
		&lastUsed, &expires, &revoked, &k.CreatedAt)
	if err != nil {
		return k, err
	}
	if lastUsed.Valid {
		k.LastUsedAt = &lastUsed.Time
	}
	if expires.Valid {
		k.ExpiresAt = &expires.Time
	}
	if revoked.Valid {
		k.RevokedAt = &revoked.Time
	}
	return k, nil
}

func (s *PostgresStore) CreateAPIKey(k APIKey) error {
	_, err := s.db.Exec(`INSERT INTO api_keys(id,user_id,name,key_hash,prefix,scopes,expires_at,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		k.ID, k.UserID, k.Name, k.KeyHash, k.Prefix, k.Scopes, k.ExpiresAt, k.CreatedAt)
	return err
}

func (s *PostgresStore) ListAPIKeysByUser(userID string) []APIKey {
	rows, err := s.db.Query(`SELECT `+apiKeyCols+` FROM api_keys WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil
	}
	defer rows.Close() //nolint:errcheck
	out := []APIKey{}
	for rows.Next() {
		if k, err := scanAPIKey(rows); err == nil {
			out = append(out, k)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListAPIKeysByUser", err)
	}
	return out
}

func (s *PostgresStore) APIKeyByHash(hash string) (APIKey, bool) {
	k, err := scanAPIKey(s.db.QueryRow(`SELECT `+apiKeyCols+` FROM api_keys WHERE key_hash=$1`, hash))
	return k, err == nil
}

func (s *PostgresStore) RevokeAPIKey(userID, id string, now time.Time) bool {
	res, err := s.db.Exec(`UPDATE api_keys SET revoked_at=$3 WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`,
		id, userID, now)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func (s *PostgresStore) RevokeAllAPIKeys(userID string, now time.Time) (int, error) {
	res, err := s.db.Exec(`UPDATE api_keys SET revoked_at=$2 WHERE user_id=$1 AND revoked_at IS NULL`,
		userID, now)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *PostgresStore) TouchAPIKey(id string, now time.Time) {
	_, _ = s.db.Exec(`UPDATE api_keys SET last_used_at=$2 WHERE id=$1`, id, now)
}

const webhookCols = `id::text,user_id::text,url,secret_enc,events,enabled,created_at,updated_at`

func scanWebhook(row interface{ Scan(...any) error }) (Webhook, error) {
	var v Webhook
	var events string
	err := row.Scan(&v.ID, &v.UserID, &v.URL, &v.SecretEnc, &events, &v.Enabled, &v.CreatedAt, &v.UpdatedAt)
	v.Events = SplitEvents(events)
	return v, err
}

func (s *PostgresStore) CreateWebhook(v Webhook) error {
	_, err := s.db.Exec(`INSERT INTO webhooks(id,user_id,url,secret_enc,events,enabled,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		v.ID, v.UserID, v.URL, v.SecretEnc, JoinEvents(v.Events), v.Enabled, v.CreatedAt, v.UpdatedAt)
	return err
}

func (s *PostgresStore) ListWebhooksByUser(userID string) []Webhook {
	rows, err := s.db.Query(`SELECT `+webhookCols+` FROM webhooks WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil
	}
	defer rows.Close() //nolint:errcheck
	out := []Webhook{}
	for rows.Next() {
		if v, err := scanWebhook(rows); err == nil {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListWebhooksByUser", err)
	}
	return out
}

func (s *PostgresStore) WebhookByID(id string) (Webhook, bool) {
	v, err := scanWebhook(s.db.QueryRow(`SELECT `+webhookCols+` FROM webhooks WHERE id=$1`, id))
	return v, err == nil
}

func (s *PostgresStore) UpdateWebhook(v Webhook) error {
	_, err := s.db.Exec(`UPDATE webhooks SET url=$2,secret_enc=$3,events=$4,enabled=$5,updated_at=$6 WHERE id=$1`,
		v.ID, v.URL, v.SecretEnc, JoinEvents(v.Events), v.Enabled, v.UpdatedAt)
	return err
}

func (s *PostgresStore) DeleteWebhook(userID, id string) bool {
	res, err := s.db.Exec(`DELETE FROM webhooks WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

const deliveryCols = `id::text,webhook_id::text,event,payload,status,response_code,error,attempts,next_retry_at,created_at,updated_at`

func scanDelivery(row interface{ Scan(...any) error }) (WebhookDelivery, error) {
	var d WebhookDelivery
	var next sql.NullTime
	err := row.Scan(&d.ID, &d.WebhookID, &d.Event, &d.Payload, &d.Status,
		&d.ResponseCode, &d.Error, &d.Attempts, &next, &d.CreatedAt, &d.UpdatedAt)
	if err == nil && next.Valid {
		d.NextRetryAt = &next.Time
	}
	return d, err
}

func (s *PostgresStore) CreateWebhookDelivery(d WebhookDelivery) error {
	_, err := s.db.Exec(`INSERT INTO webhook_deliveries(id,webhook_id,event,payload,status,response_code,error,attempts,next_retry_at,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		d.ID, d.WebhookID, d.Event, d.Payload, d.Status, d.ResponseCode, d.Error,
		d.Attempts, d.NextRetryAt, d.CreatedAt, d.UpdatedAt)
	return err
}

func (s *PostgresStore) ListWebhookDeliveries(webhookID string, limit int) []WebhookDelivery {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+deliveryCols+` FROM webhook_deliveries
		WHERE webhook_id=$1 ORDER BY created_at DESC LIMIT $2`, webhookID, limit)
	if err != nil {
		return nil
	}
	defer rows.Close() //nolint:errcheck
	out := []WebhookDelivery{}
	for rows.Next() {
		if d, err := scanDelivery(rows); err == nil {
			out = append(out, d)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListWebhookDeliveries", err)
	}
	return out
}

func (s *PostgresStore) ListDueWebhookDeliveries(now time.Time, limit int) []WebhookDelivery {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+deliveryCols+` FROM webhook_deliveries
		WHERE status IN ('pending','retrying','delivering') AND next_retry_at IS NOT NULL AND next_retry_at<=$1
		ORDER BY next_retry_at ASC LIMIT $2`, now, limit)
	if err != nil {
		return nil
	}
	defer rows.Close() //nolint:errcheck
	out := []WebhookDelivery{}
	for rows.Next() {
		if d, err := scanDelivery(rows); err == nil {
			out = append(out, d)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListDueWebhookDeliveries", err)
	}
	return out
}

func (s *PostgresStore) UpdateWebhookDelivery(d WebhookDelivery) error {
	_, err := s.db.Exec(`UPDATE webhook_deliveries SET status=$2,response_code=$3,error=$4,attempts=$5,next_retry_at=$6,updated_at=$7 WHERE id=$1`,
		d.ID, d.Status, d.ResponseCode, d.Error, d.Attempts, d.NextRetryAt, d.UpdatedAt)
	return err
}

// ClaimWebhookDelivery: one conditional UPDATE is the claim — two
// racing workers (first attempt vs retry tick, or two ticks) cannot
// both move the row to delivering; the loser matches no row because
// the winner pushed next_retry_at to the lease expiry (audit #79).
func (s *PostgresStore) ClaimWebhookDelivery(id string, now, leaseUntil time.Time) (WebhookDelivery, bool) {
	d, err := scanDelivery(s.db.QueryRow(`UPDATE webhook_deliveries
		SET status='delivering', attempts=attempts+1, next_retry_at=$3, updated_at=$2
		WHERE id=$1 AND status IN ('pending','retrying','delivering')
		  AND next_retry_at IS NOT NULL AND next_retry_at<=$2
		RETURNING `+deliveryCols, id, now, leaseUntil))
	if err != nil {
		s.logErr("ClaimWebhookDelivery", err)
		return WebhookDelivery{}, false
	}
	return d, true
}

// FinishWebhookDelivery: conditional on still holding the lease.
func (s *PostgresStore) FinishWebhookDelivery(d WebhookDelivery, leaseUntil time.Time) bool {
	res, err := s.db.Exec(`UPDATE webhook_deliveries
		SET status=$2,response_code=$3,error=$4,next_retry_at=$5,updated_at=$6
		WHERE id=$1 AND status='delivering' AND next_retry_at=$7`,
		d.ID, d.Status, d.ResponseCode, d.Error, d.NextRetryAt, d.UpdatedAt, leaseUntil)
	if err != nil {
		s.logErr("FinishWebhookDelivery", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func (s *PostgresStore) PruneWebhookDeliveries(before time.Time) {
	// Bounded batches: one tick never holds a huge delete open.
	_, err := s.db.Exec(`DELETE FROM webhook_deliveries WHERE id IN (
		SELECT id FROM webhook_deliveries
		WHERE status IN ('delivered','failed') AND updated_at<$1 LIMIT 1000)`, before)
	s.logErr("PruneWebhookDeliveries", err)
}
