-- Phase 3: files/terminal (no schema), backups, monitoring, alerts, cron.
-- Idempotent: safe to re-run.

-- Retention count per plan (number of completed backups kept per app).
ALTER TABLE plans ADD COLUMN IF NOT EXISTS backup_limit integer NOT NULL DEFAULT 3;
UPDATE plans SET backup_limit = CASE slug WHEN 'free' THEN 3 WHEN 'pro' THEN 10 WHEN 'team' THEN 30 ELSE backup_limit END;

-- Extend the Phase 0 backups table.
ALTER TABLE backups ADD COLUMN IF NOT EXISTS owner_id uuid REFERENCES users (id) ON DELETE CASCADE;
ALTER TABLE backups ADD COLUMN IF NOT EXISTS node_id uuid REFERENCES nodes (id) ON DELETE SET NULL;
ALTER TABLE backups ADD COLUMN IF NOT EXISTS size_bytes bigint NOT NULL DEFAULT 0;
ALTER TABLE backups ADD COLUMN IF NOT EXISTS error text NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN IF NOT EXISTS completed_at timestamptz;
ALTER TABLE backups DROP CONSTRAINT IF EXISTS backups_status_check;
ALTER TABLE backups ADD CONSTRAINT backups_status_check
    CHECK (status IN ('pending', 'running', 'completed', 'failed', 'restoring'));

CREATE TABLE IF NOT EXISTS backup_schedules (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    server_id  uuid NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    owner_id   uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    cron       text NOT NULL,
    storage    text NOT NULL DEFAULT 'local' CHECK (storage IN ('local', 's3')),
    retention  integer NOT NULL DEFAULT 3 CHECK (retention >= 1),
    is_active  boolean NOT NULL DEFAULT true,
    last_run_at timestamptz,
    next_run_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_backup_schedules_server ON backup_schedules (server_id);

-- Customer-provided S3-compatible target. Secret key is stored encrypted
-- by the API layer (AES-GCM when SECRET_ENCRYPTION_KEY is set).
CREATE TABLE IF NOT EXISTS storage_settings (
    owner_id    uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    s3_endpoint text NOT NULL DEFAULT '',
    s3_bucket   text NOT NULL DEFAULT '',
    s3_region   text NOT NULL DEFAULT 'us-east-1',
    s3_access_key text NOT NULL DEFAULT '',
    s3_secret_key_enc text NOT NULL DEFAULT '',
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- Time-series samples. server_id NULL = whole-VPS sample.
CREATE TABLE IF NOT EXISTS metrics (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    node_id        uuid NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    server_id      uuid REFERENCES servers (id) ON DELETE CASCADE,
    owner_id       uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    cpu_percent    double precision NOT NULL DEFAULT 0,
    memory_percent double precision NOT NULL DEFAULT 0,
    memory_mb      double precision NOT NULL DEFAULT 0,
    disk_percent   double precision NOT NULL DEFAULT 0,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_metrics_node_time ON metrics (node_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_metrics_server_time ON metrics (server_id, created_at DESC);

CREATE TABLE IF NOT EXISTS alert_settings (
    owner_id    uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    telegram_bot_token_enc text NOT NULL DEFAULT '',
    telegram_chat_id text NOT NULL DEFAULT '',
    email       text NOT NULL DEFAULT '',
    is_enabled  boolean NOT NULL DEFAULT true,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS alerts (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id     uuid REFERENCES nodes (id) ON DELETE SET NULL,
    server_id   uuid REFERENCES servers (id) ON DELETE SET NULL,
    kind        text NOT NULL,
    message     text NOT NULL,
    status      text NOT NULL DEFAULT 'sent' CHECK (status IN ('sent', 'queued', 'failed')),
    delivered_via text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_alerts_owner_time ON alerts (owner_id, created_at DESC);

CREATE TABLE IF NOT EXISTS cron_jobs (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    server_id   uuid NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    owner_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name        text NOT NULL DEFAULT '',
    cron        text NOT NULL,
    action      text NOT NULL DEFAULT 'command' CHECK (action IN ('command', 'restart')),
    command     text NOT NULL DEFAULT '',
    is_active   boolean NOT NULL DEFAULT true,
    last_run_at timestamptz,
    next_run_at timestamptz,
    last_status text NOT NULL DEFAULT '',
    last_output text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_cron_jobs_server ON cron_jobs (server_id);

CREATE TABLE IF NOT EXISTS cron_runs (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    job_id      uuid NOT NULL REFERENCES cron_jobs (id) ON DELETE CASCADE,
    status      text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'completed', 'failed')),
    output      text NOT NULL DEFAULT '',
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX IF NOT EXISTS idx_cron_runs_job ON cron_runs (job_id, started_at DESC);
