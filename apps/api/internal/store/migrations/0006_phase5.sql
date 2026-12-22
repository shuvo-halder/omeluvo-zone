-- Omeluvo Zone — 0006_phase5.sql
-- Phase 5 hardening: TOTP 2FA + recovery codes, email verification
-- tokens, agent mTLS certificate tracking.
-- email_verified_at / totp_secret already exist from 0001; the
-- IF NOT EXISTS guards keep this safe on any database age.

ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified_at timestamptz;
ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_secret text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_enabled boolean NOT NULL DEFAULT false;
-- SHA-256 hashes of one-time recovery codes (plaintext shown once).
ALTER TABLE users ADD COLUMN IF NOT EXISTS recovery_code_hashes jsonb NOT NULL DEFAULT '[]'::jsonb;

-- Single-use, expiring, hashed tokens (email verification today).
CREATE TABLE IF NOT EXISTS auth_tokens (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       text NOT NULL,               -- email_verify
    token_hash text NOT NULL UNIQUE,        -- SHA-256 of the raw token
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_auth_tokens_user_id ON auth_tokens (user_id);

-- Agent client-certificate (mTLS) issuance tracking. The certificate
-- itself lives on the customer VPS; we only record serial + expiry.
ALTER TABLE nodes ADD COLUMN IF NOT EXISTS cert_serial text NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN IF NOT EXISTS cert_expires_at timestamptz;
