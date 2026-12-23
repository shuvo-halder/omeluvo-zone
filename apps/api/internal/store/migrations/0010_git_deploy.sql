-- 0010_git_deploy.sql (audit #13)
-- Node.js git deploy: per-app git config, deployment records with build
-- logs, and a 'degraded' app status (readiness timeout) with a reason.
-- Public repositories only in v1 (no stored git tokens).
-- Idempotent: safe to re-run.

ALTER TABLE servers ADD COLUMN IF NOT EXISTS git_repo_url      text NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN IF NOT EXISTS git_branch        text NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN IF NOT EXISTS git_build_command text NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN IF NOT EXISTS git_start_command text NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN IF NOT EXISTS git_port          integer NOT NULL DEFAULT 0;
ALTER TABLE servers ADD COLUMN IF NOT EXISTS status_reason     text NOT NULL DEFAULT '';

ALTER TABLE servers DROP CONSTRAINT IF EXISTS servers_status_check;
ALTER TABLE servers ADD CONSTRAINT servers_status_check
    CHECK (status IN ('installing', 'starting', 'online', 'degraded',
                      'stopping', 'offline', 'suspended', 'error'));

CREATE TABLE IF NOT EXISTS deployments (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    server_id   uuid NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    status      text NOT NULL DEFAULT 'running'
                CHECK (status IN ('running', 'succeeded', 'failed')),
    commit_sha  text NOT NULL DEFAULT '',
    log         text NOT NULL DEFAULT '', -- capped build log (panel-side cap)
    error       text NOT NULL DEFAULT '',
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX IF NOT EXISTS idx_deployments_server_id ON deployments (server_id, started_at DESC);
