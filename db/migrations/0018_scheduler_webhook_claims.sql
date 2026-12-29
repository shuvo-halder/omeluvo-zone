-- Audit #79/#80: atomic scheduler/webhook claims + due-scan indexes.
-- Idempotent: safe to re-run.
--
-- Webhook deliveries gain a 'delivering' status: a worker claims a
-- due delivery with one conditional UPDATE (status pending/retrying,
-- or delivering with an expired lease, -> delivering with
-- next_retry_at = lease expiry), so the first attempt can no longer
-- race the retry tick into a double send.
ALTER TABLE webhook_deliveries
    DROP CONSTRAINT IF EXISTS webhook_deliveries_status_check;
ALTER TABLE webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_status_check
    CHECK (status IN ('pending', 'delivering', 'delivered', 'retrying', 'failed'));

-- Cron jobs / backup schedules gain a running marker set atomically
-- with the next_run_at advance (skip-if-running; a stale marker from
-- a crashed process is reclaimable).
ALTER TABLE cron_jobs ADD COLUMN IF NOT EXISTS running_since timestamptz;
ALTER TABLE backup_schedules ADD COLUMN IF NOT EXISTS running_since timestamptz;

-- Due scans (every 30s scheduler tick): partial indexes over active
-- rows only, ordered by next fire time.
CREATE INDEX IF NOT EXISTS idx_cron_jobs_due
    ON cron_jobs (next_run_at) WHERE is_active;
CREATE INDEX IF NOT EXISTS idx_backup_schedules_due
    ON backup_schedules (next_run_at) WHERE is_active;

-- Webhook due scan now includes expired-lease 'delivering' rows;
-- replace the 0011 partial index so it covers the claim predicate.
DROP INDEX IF EXISTS idx_webhook_deliveries_due;
CREATE INDEX idx_webhook_deliveries_due
    ON webhook_deliveries (next_retry_at)
    WHERE status IN ('pending', 'retrying', 'delivering');
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_status_retry
    ON webhook_deliveries (status, next_retry_at);

-- Retention prunes (audit entries use idx_audit_logs_created_at).
CREATE INDEX IF NOT EXISTS idx_alerts_created_at ON alerts (created_at);
CREATE INDEX IF NOT EXISTS idx_cron_runs_started_at ON cron_runs (started_at);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_terminal_updated
    ON webhook_deliveries (status, updated_at);
