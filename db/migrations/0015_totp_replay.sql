-- 0015_totp_replay.sql (audit #69)
-- TOTP replay prevention: the highest authenticator time-step already
-- accepted for a login / password change / 2FA disable. A code whose
-- step is <= this value is rejected even inside its validity window.
-- Idempotent: safe to re-run.

ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_last_used_step bigint NOT NULL DEFAULT 0;
