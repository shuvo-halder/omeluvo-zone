-- 0016_billing_gateway_status_checks.sql (audit #75)
-- Lemon Squeezy / Paddle checkouts and refund/dispute downgrades were
-- rejected by the Phase 4 CHECK constraints: gateway columns only
-- allowed bkash/nagad/stripe/manual/mock, and subscription status did
-- not include 'refunded'/'disputed' (written by downgradeToFree).
-- Idempotent: safe to re-run.

ALTER TABLE subscriptions DROP CONSTRAINT IF EXISTS subscriptions_status_check;
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_status_check
    CHECK (status IN ('trialing', 'active', 'past_due', 'grace', 'canceled', 'expired', 'refunded', 'disputed'));
ALTER TABLE subscriptions DROP CONSTRAINT IF EXISTS subscriptions_gateway_check;
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_gateway_check
    CHECK (gateway IN ('bkash', 'nagad', 'stripe', 'manual', 'mock', 'lemonsqueezy', 'paddle'));

ALTER TABLE invoices DROP CONSTRAINT IF EXISTS invoices_gateway_check;
ALTER TABLE invoices ADD CONSTRAINT invoices_gateway_check
    CHECK (gateway IN ('bkash', 'nagad', 'stripe', 'manual', 'mock', 'lemonsqueezy', 'paddle'));

ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_gateway_check;
ALTER TABLE payments ADD CONSTRAINT payments_gateway_check
    CHECK (gateway IN ('bkash', 'nagad', 'stripe', 'manual', 'mock', 'lemonsqueezy', 'paddle'));
