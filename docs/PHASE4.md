# Phase 4 — Billing + admin completion

Phase 4 turns the Phase 0 schema into a working billing system and completes
the admin panel. **No real merchant credentials exist yet** — every gateway is
config-gated by env vars, sandbox/mock-verifiable, and refuses checkout when
unconfigured rather than faking a payment. Plan prices (Pro $4.99/৳599,
Team $12.99/৳1499) remain **draft/unapproved** everywhere in the UI.

## What was built

### Billing core
- Subscription lifecycle: Free by default (synthesized on first billing
  access), upgrade via checkout, cancel (immediate or at period end),
  downgrade (at period end, no proration), one calendar month per period.
- Renewal scheduler (30s tick): at period end a renewal invoice is generated
  and the subscription enters a **7-day grace period** with paid limits
  intact. Unpaid after grace → downgrade to Free limits, invoice marked
  overdue, **data/apps are never deleted**. Cancel/pending-Free at period
  end downgrades directly without grace.
- Invoices: numbered `OZ-YYYY-000001`, currency BDT or USD, status
  draft/open/paid/void/overdue, period + description, receipt view.
- Payments ledger with idempotency keys (checkout replay returns the same
  payment/invoice), webhook event log with unique `(gateway, event_id)` for
  replay protection.
- Migration `0005_phase4.sql` (+ embedded copy, sync-tested): suspension
  columns, grace/pending-plan, invoice sequence, webhook events, ticket
  `is_admin`, `grace`/`overdue`/`partially_refunded` statuses, `mock`
  gateway.

### Gateway adapters (one interface, config-gated)
- **Stripe** (USD): Checkout Session create via API, webhook HMAC-SHA256
  signature verification with 5-minute tolerance, handles
  `checkout.session.completed`, async success, `invoice.paid`,
  `payment_intent.succeeded`, expired/failed. Webhook is the source of truth.
- **bKash** (BDT): tokenized checkout — grant token (cached), create
  payment, customer approves, callback, then **execute + query status
  server-side** before the plan changes. Sandbox base URL by default.
- **Nagad** (BDT): checkout init with RSA sensitive-data encryption +
  SHA256withRSA signing, complete, server-side verify. Implemented to the
  documented API shape and unit-tested with generated keys against a fake
  server, but **unverified against Nagad's real sandbox** (no merchant
  account yet).
- **Manual** (always available): instructions + invoice reference; admin
  marks paid after receiving bank/mobile transfer.
- **Mock** (dev/tests only): requires `BILLING_MOCK_ENABLED=true` and is
  force-disabled when `APP_ENV=production`. Clearly labeled; no money moves.

### Customer UI
- `/dashboard/billing`: current plan/usage, period end, gateway choice
  (unconfigured gateways shown disabled), upgrade, cancel/downgrade,
  invoices + receipt, payment history, grace-period banner, suspension
  banner.
- `/dashboard/support`: tickets (create/reply/close). Announcements and the
  admin banner show in the dashboard shell.

### Admin completion
- KPIs: users, VPS online/total, apps, MRR by currency, active
  subscriptions, open invoices + outstanding, suspended users, open
  tickets, gateway status.
- Users: detail, plan override, suspend/unsuspend. **No impersonation.**
- VPS/apps oversight, plans CRUD (edits survive restart), catalog
  enable/disable, invoices (mark-paid/void), payments (refund *record* —
  money moves outside the panel), announcements CRUD, tickets
  reply/close, audit viewer, settings (site name, banner, masked gateway
  config + webhook URLs). Admin-only enforcement; admin actions audited.

### Suspension
Suspended users can still log in and see a banner, existing apps keep
running, but creating apps, VPS join tokens and agent registration are
blocked (`403 account_suspended`).

## Owner setup: getting real gateways live

### bKash (BDT)
1. Apply for a bKash merchant account + tokenized checkout access
   (bKash merchant onboarding; needs trade license / business documents).
2. Sandbox first: credentials from the bKash developer portal work against
   `https://tokenized.pay.bka.sh/v1.2.0-beta` (the default); sandbox `https://tokenized.sandbox.bka.sh/v1.2.0-beta` only when set explicitly.
3. Set `BKASH_APP_KEY`, `BKASH_APP_SECRET`, `BKASH_USERNAME`,
   `BKASH_PASSWORD`. For production also set
   `BKASH_BASE_URL=https://tokenized.pay.bka.sh/v1.2.0-beta`.
4. Callback URL is sent per-payment (`API_PUBLIC_URL` must be the public
   API origin): `GET /api/v1/billing/bkash/callback`.

### Nagad (BDT)
1. Apply for a Nagad merchant account; Nagad issues a merchant ID and
   exchanges RSA keys (you generate a keypair, send them the public key,
   they send theirs).
2. Production base (default): `https://api.mynagad.com/api/dfs`; sandbox `https://sandbox-ssl.mynagad.com:10080/remote-payment-gateway-1.0/api/dfs` only when set explicitly
   (default). Production base comes with the merchant account.
3. Set `NAGAD_MERCHANT_ID`, `NAGAD_PUBLIC_KEY_PEM` (Nagad's public key),
   `NAGAD_PRIVATE_KEY_PEM` (your private key). PEM values may use literal
   `\n` escapes in env.
4. Callback: `GET /api/v1/billing/nagad/callback`.

### Stripe (USD) — eligibility warning
Stripe does not officially support Bangladesh-based merchants for payouts
as of writing; verify current eligibility before relying on it. If Stripe
is not available, use **Paddle or Lemon Squeezy** (merchant-of-record,
payouts to BD) — both adapters are implemented behind the same gateway
interface (below). If Stripe works:
1. Create account, get `STRIPE_SECRET_KEY` (`sk_live_…` / `sk_test_…`).
2. Add webhook endpoint `POST {API_PUBLIC_URL}/api/v1/webhooks/stripe`
   with events `checkout.session.completed`,
   `checkout.session.async_payment_succeeded`, `invoice.paid`,
   `payment_intent.succeeded`, `checkout.session.expired`,
   `payment_intent.payment_failed`, `charge.refunded`,
   `refund.created`, `refund.updated`, `charge.dispute.created`,
   `charge.dispute.updated`, `charge.dispute.closed`; put the signing
   secret in `STRIPE_WEBHOOK_SECRET`. Dashboard refunds are booked
   from `charge.refunded` (cumulative delta, replay-safe); disputes
   flag the payment (`dispute_status`) for admin follow-up — respond
   to disputes in the Stripe dashboard, the panel only records them.

### Lemon Squeezy (USD, merchant of record)
1. Create a store; create one product per paid plan (Pro, Team) and note
   each variant id. Variant price is overridden per checkout with
   `custom_price` = invoice total, so the charged amount always equals
   the invoice (incl. VAT if `VAT_RATE` is set).
2. API key: Settings → API. Set `LEMONSQUEEZY_API_KEY`,
   `LEMONSQUEEZY_STORE_ID`, `LEMONSQUEEZY_VARIANT_PRO`,
   `LEMONSQUEEZY_VARIANT_TEAM`.
3. Webhook: Settings → Webhooks → add
   `POST {API_PUBLIC_URL}/api/v1/webhooks/lemonsqueezy` with events
   `order_created`, `order_refunded`, `subscription_payment_success`;
   put the signing secret in `LEMONSQUEEZY_WEBHOOK_SECRET`.
4. Test mode: use a test-mode store/API key first and run a test
   checkout end to end before switching keys.

### Paddle Billing v2 (USD, merchant of record)
1. Create products/prices for Pro and Team. **Price amounts must equal
   the invoice totals tax-inclusive** (Paddle adds tax per its own
   settings; the panel's strict amount check rejects a grand total
   that differs from the invoice — audit `billing.amount_mismatch`).
   If you use `VAT_RATE`, keep that in mind when pricing.
2. Set a **default payment link** in Paddle (Checkout settings) — the
   hosted checkout URL on API-created transactions depends on it.
3. API key: Developer tools → Authentication. Set `PADDLE_API_KEY`,
   `PADDLE_PRICE_PRO`, `PADDLE_PRICE_TEAM`, and `PADDLE_ENV=sandbox`
   while testing, `production` when live (sandbox keys only work
   against `sandbox-api.paddle.com`; the adapter picks the base from
   `PADDLE_ENV`, unknown values fall back to sandbox).
4. Webhook destination: Developer tools → Notifications → add
   `POST {API_PUBLIC_URL}/api/v1/webhooks/paddle` with events
   `transaction.completed`, `transaction.paid`,
   `transaction.payment_failed`, `transaction.canceled`,
   `adjustment.created`, `adjustment.updated`; put the destination
   secret in `PADDLE_WEBHOOK_SECRET`.

### Manual
Set `MANUAL_PAYMENT_INSTRUCTIONS` (bank/bKash/Nagad personal numbers etc.).
Customers see it at checkout with their invoice number as reference; you
confirm in Admin → Payments → Mark paid.

### Env vars
See `.env.example`: `APP_ENV`, `API_PUBLIC_URL`, `BILLING_MOCK_ENABLED`,
`STRIPE_*`, `LEMONSQUEEZY_*`, `PADDLE_*`, `BKASH_*`, `NAGAD_*`,
`MANUAL_PAYMENT_INSTRUCTIONS`. Gateway
secrets are never shown in the admin UI (masked status only).

## Verification evidence

- `go vet ./...`, `go test ./...`, `go build ./...` (api) — pass.
- Billing tests: mock checkout upgrade + raised limits, invoice numbering,
  checkout idempotent replay, unconfigured gateway 503, Stripe webhook
  valid/invalid signature + replay dedup, renewal invoice + grace,
  grace-expiry downgrade + overdue, customer 403 on admin endpoints,
  suspension enforcement (join token + app create blocked, login allowed),
  manual checkout + admin mark-paid, plan edit, catalog toggle,
  announcement + ticket flow, settings secret masking.
- Gateway tests: Stripe checkout + webhook fixture against fake server,
  bKash grant/create/execute/query against fake server, Nagad RSA
  sign/encrypt/verify against fake server, mock disabled in production.
- Real PostgreSQL 16: migrations 0001–0005 apply fresh; invoice sequence,
  subscription/invoice/payment/webhook/ticket persistence verified.
- Next.js production build passes (23 routes incl. billing/support/admin).
- Live E2E: real API binary + mock gateway — register → mock checkout Pro
  → complete → plan Pro with raised limits, invoice paid.

## Honest gaps

- **No real gateway has moved money.** Stripe/bKash/Nagad/Lemon
  Squeezy/Paddle are verified against fakes/fixtures only — the Lemon
  Squeezy and Paddle adapters are **untested against their real
  sandbox/production APIs**; merchant accounts, sandbox credentials and
  Stripe BD eligibility are owner tasks (above). Expect small shape
  fixes on first sandbox checkout/webhook for each.
- Nagad adapter follows the documented shape but is unverified against
  Nagad sandbox; expect small fixes once credentials exist.
- Refunds (audit #9): admin refund calls the gateway API for Stripe
  (`POST /v1/refunds` on the captured payment_intent/charge), Lemon
  Squeezy (`POST /v1/orders/{id}/refund`), Paddle (refund adjustment),
  and bKash
  (tokenized refund endpoint with paymentID+trxID — implemented from
  the documented shape, **unverified against the real bKash sandbox**).
  Nagad/manual/mock and payments recorded before the refund reference
  was captured are labelled manual-only: the panel records the refund,
  the admin moves the money outside it, and the API/UI say so.
  Partial refunds supported; gateway failure leaves the payment paid
  and retryable. No proration or coupons.
- VAT (audit #9): `VAT_RATE` percent (default 0) is added on top of
  plan prices at invoice creation; invoices carry
  subtotal/tax/total + rate. Existing invoices are never repriced.
- Dunning emails (audit #9): renewal reminder 3 days before period
  end, grace-started, and downgrade warning 2 days before grace ends,
  deduped per subscription+stage+period (`billing_reminders`).
  SMTP-gated; dev-logged when SMTP is unset.
- **Auto-charge decision:** renewal stays invoice + manual
  re-checkout for now (no stored-card auto-charge). Stripe is one-off
  Checkout per period, not a Stripe Subscription; bKash recurring is
  likewise future work. The dunning emails above are the mitigation
  until a gateway with working recurring billing is live.
- Real Docker/Caddy/SSL/app boots remain unverified (no Docker in the dev
  VM) — first real VPS run is still the acceptance gate from Phases 1–3.
- `install-agent.sh` is still not served; generated app secrets are still
  plaintext JSON in Postgres (Phase 5).

Refund/dispute plan policy (#65): a full refund keeps the paid plan until
period end (cancel scheduled, then Free); a charge dispute downgrades to
Free immediately. Invoice payment grants are atomic (conditional
open/overdue -> paid claim), so concurrent webhooks cannot double-extend.
