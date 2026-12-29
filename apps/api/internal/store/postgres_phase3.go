package store

import (
	"database/sql"
	"errors"
	"time"
)

// PostgreSQL Phase 3: backups, metrics, alerts, cron (migration 0004).

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}
func nullUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

const backupCols = `id::text,server_id::text,COALESCE(owner_id::text,''),COALESCE(node_id::text,''),name,storage,path,size_bytes,status,error,created_at,completed_at`

func scanBackup(row interface{ Scan(...any) error }) (Backup, error) {
	var b Backup
	var completed sql.NullTime
	err := row.Scan(&b.ID, &b.ServerID, &b.OwnerID, &b.NodeID, &b.Name, &b.Storage, &b.Path,
		&b.SizeBytes, &b.Status, &b.Error, &b.CreatedAt, &completed)
	if completed.Valid {
		b.CompletedAt = &completed.Time
	}
	return b, err
}

func (s *PostgresStore) CreateBackup(b Backup) error {
	_, err := s.db.Exec(`INSERT INTO backups(id,server_id,owner_id,node_id,name,storage,path,size_bytes,size_mb,status,error,created_at,completed_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		b.ID, b.ServerID, nullUUID(b.OwnerID), nullUUID(b.NodeID), b.Name, b.Storage, b.Path,
		b.SizeBytes, b.SizeBytes/(1024*1024), b.Status, b.Error, b.CreatedAt, nullTime(b.CompletedAt))
	return err
}
func (s *PostgresStore) BackupByID(id string) (Backup, bool) {
	b, err := scanBackup(s.db.QueryRow(`SELECT `+backupCols+` FROM backups WHERE id=$1`, id))
	if err != nil {
		s.logErr("BackupByID", err)
		return Backup{}, false
	}
	return b, true
}
func (s *PostgresStore) ListBackupsByServer(serverID string) []Backup {
	rows, err := s.db.Query(`SELECT `+backupCols+` FROM backups WHERE server_id=$1 ORDER BY created_at DESC`, serverID)
	if err != nil {
		s.logErr("ListBackupsByServer", err)
		return nil
	}
	defer rows.Close()
	out := []Backup{}
	for rows.Next() {
		if b, err := scanBackup(rows); err == nil {
			out = append(out, b)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListBackupsByServer", err)
	}
	return out
}
func (s *PostgresStore) UpdateBackup(b Backup) error {
	res, err := s.db.Exec(`UPDATE backups SET name=$2,storage=$3,path=$4,size_bytes=$5,size_mb=$6,status=$7,error=$8,completed_at=$9 WHERE id=$1`,
		b.ID, b.Name, b.Storage, b.Path, b.SizeBytes, b.SizeBytes/(1024*1024), b.Status, b.Error, nullTime(b.CompletedAt))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
func (s *PostgresStore) DeleteBackup(id string) error {
	res, err := s.db.Exec(`DELETE FROM backups WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const backupSchedCols = `id::text,server_id::text,owner_id::text,cron,storage,retention,is_active,last_run_at,next_run_at,running_since,created_at`

func scanBackupSchedule(row interface{ Scan(...any) error }) (BackupSchedule, error) {
	var v BackupSchedule
	var last, next, running sql.NullTime
	err := row.Scan(&v.ID, &v.ServerID, &v.OwnerID, &v.Cron, &v.Storage, &v.Retention, &v.Active, &last, &next, &running, &v.CreatedAt)
	if last.Valid {
		v.LastRunAt = &last.Time
	}
	if next.Valid {
		v.NextRunAt = &next.Time
	}
	if running.Valid {
		v.RunningSince = &running.Time
	}
	return v, err
}
func (s *PostgresStore) listBackupSchedules(where string, args ...any) []BackupSchedule {
	rows, err := s.db.Query(`SELECT `+backupSchedCols+` FROM backup_schedules WHERE `+where+` ORDER BY created_at`, args...)
	if err != nil {
		s.logErr("listBackupSchedules", err)
		return nil
	}
	defer rows.Close()
	out := []BackupSchedule{}
	for rows.Next() {
		if v, err := scanBackupSchedule(rows); err == nil {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("listBackupSchedules", err)
	}
	return out
}
func (s *PostgresStore) CreateBackupSchedule(v BackupSchedule) error {
	_, err := s.db.Exec(`INSERT INTO backup_schedules(id,server_id,owner_id,cron,storage,retention,is_active,last_run_at,next_run_at,running_since,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		v.ID, v.ServerID, v.OwnerID, v.Cron, v.Storage, v.Retention, v.Active, nullTime(v.LastRunAt), nullTime(v.NextRunAt), nullTime(v.RunningSince), v.CreatedAt)
	return err
}
func (s *PostgresStore) ListBackupSchedulesByServer(serverID string) []BackupSchedule {
	return s.listBackupSchedules(`server_id=$1`, serverID)
}
func (s *PostgresStore) ListDueBackupSchedules(now time.Time) []BackupSchedule {
	return s.listBackupSchedules(`is_active AND next_run_at IS NOT NULL AND next_run_at <= $1`, now)
}
func (s *PostgresStore) UpdateBackupSchedule(v BackupSchedule) error {
	res, err := s.db.Exec(`UPDATE backup_schedules SET cron=$2,storage=$3,retention=$4,is_active=$5,last_run_at=$6,next_run_at=$7,running_since=$8 WHERE id=$1`,
		v.ID, v.Cron, v.Storage, v.Retention, v.Active, nullTime(v.LastRunAt), nullTime(v.NextRunAt), nullTime(v.RunningSince))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
func (s *PostgresStore) DeleteBackupSchedule(id, ownerID string) error {
	res, err := s.db.Exec(`DELETE FROM backup_schedules WHERE id=$1 AND owner_id=$2`, id, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) StorageSettingsByOwner(ownerID string) (StorageSettings, bool) {
	var v StorageSettings
	err := s.db.QueryRow(`SELECT owner_id::text,s3_endpoint,s3_bucket,s3_region,s3_access_key,s3_secret_key_enc
		FROM storage_settings WHERE owner_id=$1`, ownerID).
		Scan(&v.OwnerID, &v.S3Endpoint, &v.S3Bucket, &v.S3Region, &v.S3AccessKey, &v.S3SecretKeyEnc)
	if err != nil {
		s.logErr("StorageSettingsByOwner", err)
		return StorageSettings{}, false
	}
	return v, true
}
func (s *PostgresStore) UpsertStorageSettings(v StorageSettings) error {
	_, err := s.db.Exec(`INSERT INTO storage_settings(owner_id,s3_endpoint,s3_bucket,s3_region,s3_access_key,s3_secret_key_enc)
		VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(owner_id) DO UPDATE SET s3_endpoint=EXCLUDED.s3_endpoint,
		s3_bucket=EXCLUDED.s3_bucket,s3_region=EXCLUDED.s3_region,s3_access_key=EXCLUDED.s3_access_key,
		s3_secret_key_enc=EXCLUDED.s3_secret_key_enc,updated_at=now()`,
		v.OwnerID, v.S3Endpoint, v.S3Bucket, v.S3Region, v.S3AccessKey, v.S3SecretKeyEnc)
	return err
}

func (s *PostgresStore) AddMetric(m Metric) {
	_, err := s.db.Exec(`INSERT INTO metrics(node_id,server_id,owner_id,cpu_percent,memory_percent,memory_mb,disk_percent,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		m.NodeID, nullUUID(m.ServerID), m.OwnerID, m.CPUPercent, m.MemoryPercent, m.MemoryMB, m.DiskPercent, m.At)
	s.logErr("AddMetric", err)
}
func (s *PostgresStore) ListMetrics(nodeID, serverID string, since time.Time, limit int) []Metric {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.Query(`SELECT node_id::text,COALESCE(server_id::text,''),owner_id::text,cpu_percent,memory_percent,memory_mb,disk_percent,created_at
		FROM metrics WHERE node_id=$1 AND COALESCE(server_id::text,'')=$2 AND created_at >= $3
		ORDER BY created_at DESC LIMIT $4`, nodeID, serverID, since, limit)
	if err != nil {
		s.logErr("ListMetrics", err)
		return nil
	}
	defer rows.Close()
	out := []Metric{}
	for rows.Next() {
		var m Metric
		if err := rows.Scan(&m.NodeID, &m.ServerID, &m.OwnerID, &m.CPUPercent, &m.MemoryPercent, &m.MemoryMB, &m.DiskPercent, &m.At); err == nil {
			out = append(out, m)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListMetrics", err)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}
func (s *PostgresStore) PruneMetrics(before time.Time) {
	_, err := s.db.Exec(`DELETE FROM metrics WHERE created_at < $1`, before)
	s.logErr("PruneMetrics", err)
}
func (s *PostgresStore) ListAllNodes() []Node {
	rows, err := s.db.Query(`SELECT ` + nodeCols + ` FROM nodes ORDER BY created_at`)
	if err != nil {
		s.logErr("ListAllNodes", err)
		return nil
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		if n, err := scanNode(rows); err == nil {
			out = append(out, n)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListAllNodes", err)
	}
	return out
}

func (s *PostgresStore) AlertSettingsByOwner(ownerID string) (AlertSettings, bool) {
	var v AlertSettings
	err := s.db.QueryRow(`SELECT owner_id::text,telegram_bot_token_enc,telegram_chat_id,email,is_enabled
		FROM alert_settings WHERE owner_id=$1`, ownerID).
		Scan(&v.OwnerID, &v.TelegramBotTokenEnc, &v.TelegramChatID, &v.Email, &v.Enabled)
	if err != nil {
		s.logErr("AlertSettingsByOwner", err)
		return AlertSettings{}, false
	}
	return v, true
}
func (s *PostgresStore) UpsertAlertSettings(v AlertSettings) error {
	_, err := s.db.Exec(`INSERT INTO alert_settings(owner_id,telegram_bot_token_enc,telegram_chat_id,email,is_enabled)
		VALUES($1,$2,$3,$4,$5) ON CONFLICT(owner_id) DO UPDATE SET telegram_bot_token_enc=EXCLUDED.telegram_bot_token_enc,
		telegram_chat_id=EXCLUDED.telegram_chat_id,email=EXCLUDED.email,is_enabled=EXCLUDED.is_enabled,updated_at=now()`,
		v.OwnerID, v.TelegramBotTokenEnc, v.TelegramChatID, v.Email, v.Enabled)
	return err
}
func (s *PostgresStore) AddAlert(a Alert) {
	_, err := s.db.Exec(`INSERT INTO alerts(id,owner_id,node_id,server_id,kind,message,status,delivered_via,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		a.ID, a.OwnerID, nullUUID(a.NodeID), nullUUID(a.ServerID), a.Kind, a.Message, a.Status, a.DeliveredVia, a.CreatedAt)
	s.logErr("AddAlert", err)
}
func (s *PostgresStore) ListAlertsByOwner(ownerID string, limit int) []Alert {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id::text,owner_id::text,COALESCE(node_id::text,''),COALESCE(server_id::text,''),
		kind,message,status,delivered_via,created_at FROM alerts WHERE owner_id=$1 ORDER BY created_at DESC LIMIT $2`, ownerID, limit)
	if err != nil {
		s.logErr("ListAlertsByOwner", err)
		return nil
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		if err := rows.Scan(&a.ID, &a.OwnerID, &a.NodeID, &a.ServerID, &a.Kind, &a.Message, &a.Status, &a.DeliveredVia, &a.CreatedAt); err == nil {
			out = append(out, a)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListAlertsByOwner", err)
	}
	return out
}
func (s *PostgresStore) LastAlertAt(ownerID, kind, serverID, nodeID string) (time.Time, bool) {
	var t sql.NullTime
	err := s.db.QueryRow(`SELECT MAX(created_at) FROM alerts WHERE owner_id=$1 AND kind=$2
		AND COALESCE(server_id::text,'')=$3 AND COALESCE(node_id::text,'')=$4`, ownerID, kind, serverID, nodeID).Scan(&t)
	if err != nil {
		s.logErr("LastAlertAt", err)
		return time.Time{}, false
	}
	return t.Time, t.Valid
}

const cronCols = `id::text,server_id::text,owner_id::text,name,cron,action,command,is_active,last_run_at,next_run_at,last_status,last_output,running_since,created_at`

func scanCronJob(row interface{ Scan(...any) error }) (CronJob, error) {
	var v CronJob
	var last, next, running sql.NullTime
	err := row.Scan(&v.ID, &v.ServerID, &v.OwnerID, &v.Name, &v.Cron, &v.Action, &v.Command, &v.Active,
		&last, &next, &v.LastStatus, &v.LastOutput, &running, &v.CreatedAt)
	if last.Valid {
		v.LastRunAt = &last.Time
	}
	if next.Valid {
		v.NextRunAt = &next.Time
	}
	if running.Valid {
		v.RunningSince = &running.Time
	}
	return v, err
}
func (s *PostgresStore) listCronJobs(where string, args ...any) []CronJob {
	rows, err := s.db.Query(`SELECT `+cronCols+` FROM cron_jobs WHERE `+where+` ORDER BY created_at`, args...)
	if err != nil {
		s.logErr("listCronJobs", err)
		return nil
	}
	defer rows.Close()
	out := []CronJob{}
	for rows.Next() {
		if v, err := scanCronJob(rows); err == nil {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("listCronJobs", err)
	}
	return out
}
func (s *PostgresStore) CreateCronJob(v CronJob) error {
	_, err := s.db.Exec(`INSERT INTO cron_jobs(id,server_id,owner_id,name,cron,action,command,is_active,last_run_at,next_run_at,last_status,last_output,running_since,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		v.ID, v.ServerID, v.OwnerID, v.Name, v.Cron, v.Action, v.Command, v.Active,
		nullTime(v.LastRunAt), nullTime(v.NextRunAt), v.LastStatus, TruncateCronOutput(v.LastOutput), nullTime(v.RunningSince), v.CreatedAt)
	return err
}
func (s *PostgresStore) ListCronJobsByServer(serverID string) []CronJob {
	return s.listCronJobs(`server_id=$1`, serverID)
}
func (s *PostgresStore) ListDueCronJobs(now time.Time) []CronJob {
	return s.listCronJobs(`is_active AND next_run_at IS NOT NULL AND next_run_at <= $1`, now)
}
func (s *PostgresStore) UpdateCronJob(v CronJob) error {
	res, err := s.db.Exec(`UPDATE cron_jobs SET name=$2,cron=$3,action=$4,command=$5,is_active=$6,last_run_at=$7,
		next_run_at=$8,last_status=$9,last_output=$10,running_since=$11 WHERE id=$1`,
		v.ID, v.Name, v.Cron, v.Action, v.Command, v.Active, nullTime(v.LastRunAt), nullTime(v.NextRunAt), v.LastStatus, TruncateCronOutput(v.LastOutput), nullTime(v.RunningSince))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
func (s *PostgresStore) DeleteCronJob(id, ownerID string) error {
	res, err := s.db.Exec(`DELETE FROM cron_jobs WHERE id=$1 AND owner_id=$2`, id, ownerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
func (s *PostgresStore) AddCronRun(r CronRun) {
	_, err := s.db.Exec(`INSERT INTO cron_runs(id,job_id,status,output,started_at,finished_at) VALUES($1,$2,$3,$4,$5,$6)`,
		r.ID, r.JobID, r.Status, TruncateCronOutput(r.Output), r.StartedAt, nullTime(r.FinishedAt))
	s.logErr("AddCronRun", err)
}
func (s *PostgresStore) UpdateCronRun(r CronRun) {
	_, err := s.db.Exec(`UPDATE cron_runs SET status=$2,output=$3,finished_at=$4 WHERE id=$1`,
		r.ID, r.Status, TruncateCronOutput(r.Output), nullTime(r.FinishedAt))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.logErr("UpdateCronRun", err)
	}
}
func (s *PostgresStore) ListCronRuns(jobID string, limit int) []CronRun {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id::text,job_id::text,status,output,started_at,finished_at
		FROM cron_runs WHERE job_id=$1 ORDER BY started_at DESC LIMIT $2`, jobID, limit)
	if err != nil {
		s.logErr("ListCronRuns", err)
		return nil
	}
	defer rows.Close()
	out := []CronRun{}
	for rows.Next() {
		var r CronRun
		var fin sql.NullTime
		if err := rows.Scan(&r.ID, &r.JobID, &r.Status, &r.Output, &r.StartedAt, &fin); err == nil {
			if fin.Valid {
				r.FinishedAt = &fin.Time
			}
			out = append(out, r)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListCronRuns", err)
	}
	return out
}

// --- scheduler claims, caps, retention (audit #79) -------------------------

// createWithinLimits serializes creates per owner (owner row lock,
// same pattern as CreateServerWithinLimit) so caps cannot be raced.
func (s *PostgresStore) createWithinLimits(ownerID, table string, perApp, perOwner int, serverID string, insert func(tx *sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	var id string
	if err := tx.QueryRow(`SELECT id::text FROM users WHERE id=$1 FOR UPDATE`, ownerID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var app, owner int
	// table is a compile-time constant at both call sites.
	if err := tx.QueryRow(`SELECT count(*) FILTER (WHERE server_id=$2), count(*) FROM `+table+` WHERE owner_id=$1`,
		ownerID, serverID).Scan(&app, &owner); err != nil {
		return err
	}
	if (perApp > 0 && app >= perApp) || (perOwner > 0 && owner >= perOwner) {
		return ErrPlanLimitExceeded
	}
	if err := insert(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) CreateBackupScheduleWithinLimits(v BackupSchedule, perApp, perOwner int) error {
	return s.createWithinLimits(v.OwnerID, "backup_schedules", perApp, perOwner, v.ServerID, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO backup_schedules(id,server_id,owner_id,cron,storage,retention,is_active,last_run_at,next_run_at,running_since,created_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
			v.ID, v.ServerID, v.OwnerID, v.Cron, v.Storage, v.Retention, v.Active,
			nullTime(v.LastRunAt), nullTime(v.NextRunAt), nullTime(v.RunningSince), v.CreatedAt)
		return err
	})
}

func (s *PostgresStore) CreateCronJobWithinLimits(v CronJob, perApp, perOwner int) error {
	return s.createWithinLimits(v.OwnerID, "cron_jobs", perApp, perOwner, v.ServerID, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO cron_jobs(id,server_id,owner_id,name,cron,action,command,is_active,last_run_at,next_run_at,last_status,last_output,running_since,created_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			v.ID, v.ServerID, v.OwnerID, v.Name, v.Cron, v.Action, v.Command, v.Active,
			nullTime(v.LastRunAt), nullTime(v.NextRunAt), v.LastStatus,
			TruncateCronOutput(v.LastOutput), nullTime(v.RunningSince), v.CreatedAt)
		return err
	})
}

// ClaimBackupSchedule: conditional advance — only the tick that
// still sees the expected next_run_at (and no live running marker)
// wins; everyone else matches zero rows and skips.
func (s *PostgresStore) ClaimBackupSchedule(id string, expectedNext, newNext, now, staleBefore time.Time) bool {
	res, err := s.db.Exec(`UPDATE backup_schedules
		SET next_run_at=$3, last_run_at=$4, running_since=$4
		WHERE id=$1 AND is_active AND next_run_at=$2
		  AND (running_since IS NULL OR running_since<$5)`,
		id, expectedNext, newNext, now, staleBefore)
	if err != nil {
		s.logErr("ClaimBackupSchedule", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func (s *PostgresStore) FinishBackupSchedule(id string, claimedAt time.Time) bool {
	res, err := s.db.Exec(`UPDATE backup_schedules SET running_since=NULL
		WHERE id=$1 AND running_since=$2`, id, claimedAt)
	if err != nil {
		s.logErr("FinishBackupSchedule", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func (s *PostgresStore) DisableBackupSchedule(id string, expectedNext time.Time) bool {
	res, err := s.db.Exec(`UPDATE backup_schedules
		SET is_active=false, next_run_at=NULL, running_since=NULL
		WHERE id=$1 AND is_active AND next_run_at=$2`, id, expectedNext)
	if err != nil {
		s.logErr("DisableBackupSchedule", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func (s *PostgresStore) ClaimCronJob(id string, expectedNext, newNext, now, staleBefore time.Time) bool {
	res, err := s.db.Exec(`UPDATE cron_jobs
		SET next_run_at=$3, last_run_at=$4, running_since=$4
		WHERE id=$1 AND is_active AND next_run_at=$2
		  AND (running_since IS NULL OR running_since<$5)`,
		id, expectedNext, newNext, now, staleBefore)
	if err != nil {
		s.logErr("ClaimCronJob", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

// FinishCronJob updates only last_* + the running marker, never
// next_run_at/cron/command (audit #79).
func (s *PostgresStore) FinishCronJob(id string, claimedAt time.Time, status, output string) bool {
	res, err := s.db.Exec(`UPDATE cron_jobs
		SET last_status=$3, last_output=$4, running_since=NULL
		WHERE id=$1 AND running_since=$2`,
		id, claimedAt, status, TruncateCronOutput(output))
	if err != nil {
		s.logErr("FinishCronJob", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func (s *PostgresStore) DisableCronJob(id string, expectedNext time.Time) bool {
	res, err := s.db.Exec(`UPDATE cron_jobs
		SET is_active=false, next_run_at=NULL, running_since=NULL
		WHERE id=$1 AND is_active AND next_run_at=$2`, id, expectedNext)
	if err != nil {
		s.logErr("DisableCronJob", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func (s *PostgresStore) PruneAlerts(before time.Time) {
	_, err := s.db.Exec(`DELETE FROM alerts WHERE id IN (
		SELECT id FROM alerts WHERE created_at<$1 LIMIT 1000)`, before)
	s.logErr("PruneAlerts", err)
}

func (s *PostgresStore) PruneCronRuns(before time.Time) {
	_, err := s.db.Exec(`DELETE FROM cron_runs WHERE id IN (
		SELECT id FROM cron_runs
		WHERE finished_at IS NOT NULL AND started_at<$1 LIMIT 1000)`, before)
	s.logErr("PruneCronRuns", err)
}
