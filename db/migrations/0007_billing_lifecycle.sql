-- 0007_billing_lifecycle.sql (audit #9)
-- VAT on invoices, gateway refund tracking on payments, and a
-- dedupe ledger for renewal/dunning reminder emails.
-- Idempotent: safe to re-run. Existing invoices keep their totals:
-- subtotal is backfilled from amount_minor and tax stays 0.

ALTER TABLE invoices ADD COLUMN IF NOT EXISTS subtotal_minor bigint NOT NULL DEFAULT 0;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS tax_minor bigint NOT NULL DEFAULT 0;
-- VAT rate at issue time, basis points (1500 = 15.00%).
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS tax_rate_bps integer NOT NULL DEFAULT 0;
UPDATE invoices SET subtotal_minor = amount_minor - tax_minor WHERE subtotal_minor = 0;

-- Gateway-side payment reference needed for refunds (Stripe
-- payment_intent/charge id, bKash trxID). gateway_txn_id stays the
-- checkout reference (Stripe session id, bKash paymentID).
ALTER TABLE payments ADD COLUMN IF NOT EXISTS gateway_payment_ref text NOT NULL DEFAULT '';
-- '' | gateway_refunded | manual_refund_recorded | refund_failed
ALTER TABLE payments ADD COLUMN IF NOT EXISTS refund_status text NOT NULL DEFAULT '';
ALTER TABLE payments ADD COLUMN IF NOT EXISTS refund_gateway_ref text NOT NULL DEFAULT '';
ALTER TABLE payments ADD COLUMN IF NOT EXISTS refund_amount_minor bigint NOT NULL DEFAULT 0;
ALTER TABLE payments ADD COLUMN IF NOT EXISTS refunded_at timestamptz;

-- One row per (subscription, stage, period) reminder actually sent
-- (or dev-logged when SMTP is unset), so the 30s scheduler tick can
-- never send the same dunning stage twice.
CREATE TABLE IF NOT EXISTS billing_reminders (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    dedupe_key text NOT NULL UNIQUE,
    user_id    uuid REFERENCES users (id) ON DELETE CASCADE,
    stage      text NOT NULL, -- renewal_3d | grace_started | downgrade_warning
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_billing_reminders_user_id ON billing_reminders (user_id);
