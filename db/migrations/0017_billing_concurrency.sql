-- 0017_billing_concurrency.sql (audit #76)
-- Optimistic-concurrency version on subscriptions (stale whole-row
-- saves must not resurrect a downgraded/refunded subscription), the
-- granting payment on invoices (concurrent duplicate delivery of the
-- granting payment is not a double charge), and the processed-refund
-- ledger on payments (replayed partial refunds must not double-count).
-- Idempotent: safe to re-run.

ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS version bigint NOT NULL DEFAULT 0;

ALTER TABLE invoices ADD COLUMN IF NOT EXISTS granting_payment_id text NOT NULL DEFAULT '';
-- Backfill where exactly one paid-ish payment exists for the invoice.
UPDATE invoices SET granting_payment_id = (
    SELECT p.id::text FROM payments p
    WHERE p.invoice_id = invoices.id
      AND p.status IN ('paid', 'partially_refunded', 'refunded')
    ORDER BY p.created_at LIMIT 1)
WHERE granting_payment_id = '' AND status IN ('paid', 'refunded')
  AND (SELECT count(*) FROM payments p
       WHERE p.invoice_id = invoices.id
         AND p.status IN ('paid', 'partially_refunded', 'refunded')) = 1;

-- JSON array of gateway refund ids already booked against the payment.
ALTER TABLE payments ADD COLUMN IF NOT EXISTS processed_refund_ids text NOT NULL DEFAULT '[]';
UPDATE payments SET processed_refund_ids = jsonb_build_array(refund_gateway_ref)::text
WHERE refund_gateway_ref <> '' AND processed_refund_ids = '[]';
