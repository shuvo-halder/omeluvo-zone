-- 0012_api_keys_shape_fix.sql
-- Reconcile pre-existing Phase 0 api_keys shape (see 0011 note).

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
