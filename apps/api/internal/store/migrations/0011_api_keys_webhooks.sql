-- 0011_api_keys_webhooks.sql
-- Developer API keys (hashed, scoped) + outbound webhooks with signed
-- deliveries and retries. Idempotent: safe to re-run.

CREATE TABLE IF NOT EXISTS api_keys (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         text NOT NULL DEFAULT '',
    key_hash     text NOT NULL UNIQUE, -- sha256 hex of the full key
    prefix       text NOT NULL DEFAULT '', -- display prefix, e.g. oz_live_ab12
    scopes       text NOT NULL DEFAULT 'read' CHECK (scopes IN ('read', 'write')),
    last_used_at timestamptz,
    expires_at   timestamptz,
    revoked_at   timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_api_keys_user_id ON api_keys (user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS webhooks (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    url        text NOT NULL,
    secret_enc text NOT NULL DEFAULT '', -- AES-256-GCM (enc:v1:...) when configured
    events     text NOT NULL DEFAULT '', -- comma-separated event names
    enabled    boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_webhooks_user_id ON webhooks (user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS webhook_deliveries (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    webhook_id    uuid NOT NULL REFERENCES webhooks (id) ON DELETE CASCADE,
    event         text NOT NULL,
    payload       text NOT NULL DEFAULT '', -- exact JSON body sent (for retries)
    status        text NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending', 'delivered', 'retrying', 'failed')),
    response_code integer NOT NULL DEFAULT 0,
    error         text NOT NULL DEFAULT '',
    attempts      integer NOT NULL DEFAULT 0,
    next_retry_at timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_webhook
    ON webhook_deliveries (webhook_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_due
    ON webhook_deliveries (next_retry_at) WHERE status IN ('pending', 'retrying');

-- Phase 0 schema already had an api_keys table (scopes jsonb, no
-- prefix/revoked_at); CREATE TABLE IF NOT EXISTS above is a no-op there,
-- so reconcile the shape idempotently.
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS prefix text NOT NULL DEFAULT '';
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS revoked_at timestamptz;
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_name = 'api_keys' AND column_name = 'scopes'
                 AND data_type = 'jsonb') THEN
        ALTER TABLE api_keys ALTER COLUMN scopes DROP DEFAULT;
        ALTER TABLE api_keys ALTER COLUMN scopes TYPE text
            USING CASE WHEN scopes @> '["write"]'::jsonb THEN 'write' ELSE 'read' END;
        ALTER TABLE api_keys ALTER COLUMN scopes SET DEFAULT 'read';
    END IF;
END $$;
