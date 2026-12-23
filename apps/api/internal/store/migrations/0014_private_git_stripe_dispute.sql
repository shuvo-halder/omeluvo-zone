-- 0014_private_git_stripe_dispute.sql
-- Private GitHub repo deploy: per-app fine-grained PAT, AES-256-GCM
-- encrypted (enc:v1:...), never returned by the API.
-- Stripe disputes: admin-visible flag from charge.dispute.* webhooks.
-- Idempotent: safe to re-run.

ALTER TABLE servers ADD COLUMN IF NOT EXISTS git_token_enc text NOT NULL DEFAULT '';

ALTER TABLE payments ADD COLUMN IF NOT EXISTS dispute_status text NOT NULL DEFAULT '';
ALTER TABLE payments ADD COLUMN IF NOT EXISTS dispute_ref    text NOT NULL DEFAULT '';
ALTER TABLE payments ADD COLUMN IF NOT EXISTS disputed_at    timestamptz;
