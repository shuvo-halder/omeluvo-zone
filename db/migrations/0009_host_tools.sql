-- 0009_host_tools.sql (audit #12)
-- Per-node opt-in for host tools (host command exec, firewall allow
-- rules, SSH authorized_keys). Default OFF: the owner must explicitly
-- enable it per VPS; owner/admin team role is also required by the API.
-- Idempotent: safe to re-run.

ALTER TABLE nodes ADD COLUMN IF NOT EXISTS host_tools_enabled boolean NOT NULL DEFAULT false;
