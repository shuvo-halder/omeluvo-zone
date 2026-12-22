-- Phase 4: billing lifecycle, gateway webhooks, suspension, admin completion.
-- Idempotent: safe to re-run. Prices remain drafts until owner approval.

ALTER TABLE users ADD COLUMN IF NOT EXISTS suspended_at timestamptz;
ALTER TABLE users ADD COLUMN IF NOT EXISTS suspension_reason text NOT NULL DEFAULT '';

ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS grace_ends_at timestamptz;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS pending_plan_slug text NOT NULL DEFAULT '';
ALTER TABLE subscriptions DROP CONSTRAINT IF EXISTS subscriptions_status_check;
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_status_check
    CHECK (status IN ('trialing', 'active', 'past_due', 'grace', 'canceled', 'expired'));
ALTER TABLE subscriptions DROP CONSTRAINT IF EXISTS subscriptions_gateway_check;
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_gateway_check
    CHECK (gateway IN ('bkash', 'nagad', 'stripe', 'manual', 'mock'));
CREATE UNIQUE INDEX IF NOT EXISTS idx_subscriptions_one_current
    ON subscriptions (user_id) WHERE status IN ('trialing', 'active', 'past_due', 'grace');

CREATE SEQUENCE IF NOT EXISTS invoice_number_seq;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS number text;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS plan_slug text NOT NULL DEFAULT '';
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS description text NOT NULL DEFAULT '';
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS period_start timestamptz;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS period_end timestamptz;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS idempotency_key text;
UPDATE invoices SET number = 'OZ-LEGACY-' || left(id::text, 8) WHERE number IS NULL;
ALTER TABLE invoices ALTER COLUMN number SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_invoices_number ON invoices (number);
CREATE UNIQUE INDEX IF NOT EXISTS idx_invoices_idempotency
    ON invoices (idempotency_key) WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';
ALTER TABLE invoices DROP CONSTRAINT IF EXISTS invoices_status_check;
ALTER TABLE invoices ADD CONSTRAINT invoices_status_check
    CHECK (status IN ('draft', 'open', 'paid', 'failed', 'refunded', 'void', 'overdue'));
ALTER TABLE invoices DROP CONSTRAINT IF EXISTS invoices_gateway_check;
ALTER TABLE invoices ADD CONSTRAINT invoices_gateway_check
    CHECK (gateway IN ('bkash', 'nagad', 'stripe', 'manual', 'mock'));

ALTER TABLE payments ADD COLUMN IF NOT EXISTS idempotency_key text NOT NULL DEFAULT '';
ALTER TABLE payments ADD COLUMN IF NOT EXISTS reference text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_payments_idempotency
    ON payments (idempotency_key) WHERE idempotency_key <> '';
ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_gateway_check;
ALTER TABLE payments ADD CONSTRAINT payments_gateway_check
    CHECK (gateway IN ('bkash', 'nagad', 'stripe', 'manual', 'mock'));
ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_status_check;
ALTER TABLE payments ADD CONSTRAINT payments_status_check
    CHECK (status IN ('pending', 'paid', 'failed', 'refunded', 'partially_refunded'));

CREATE TABLE IF NOT EXISTS webhook_events (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    gateway      text NOT NULL,
    event_id     text NOT NULL,
    event_type   text NOT NULL DEFAULT '',
    payload      jsonb NOT NULL DEFAULT '{}'::jsonb,
    processed_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (gateway, event_id)
);
CREATE INDEX IF NOT EXISTS idx_webhook_events_gateway_time
    ON webhook_events (gateway, created_at DESC);

ALTER TABLE ticket_replies ADD COLUMN IF NOT EXISTS is_admin boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS idx_tickets_status_time ON tickets (status, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_announcements_window ON announcements (is_active, starts_at, ends_at);
