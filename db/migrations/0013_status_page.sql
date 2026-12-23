-- Public status page: periodic self-check history + incident kinds.
CREATE TABLE IF NOT EXISTS status_checks (
    id                uuid PRIMARY KEY,
    checked_at        timestamptz NOT NULL,
    api_ok            boolean NOT NULL,
    db_ok             boolean NOT NULL,
    agent_online_count integer NOT NULL DEFAULT 0,
    nodes_total       integer NOT NULL DEFAULT 0,
    latency_ms        integer NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_status_checks_checked_at
    ON status_checks (checked_at DESC);

-- Announcements double as status incidents/maintenance notices.
ALTER TABLE announcements ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'announcement';
ALTER TABLE announcements ADD COLUMN IF NOT EXISTS status text NOT NULL DEFAULT '';
