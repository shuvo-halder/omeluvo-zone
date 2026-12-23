# Audit fixes

Fixes for the 2026-12-23 audit issues, one commit per issue on branch
`fix-audit-issues`. Each entry records the evidence, the fix, and what
remains unverified (no live VPS / merchant accounts exist yet, so
production behaviour is still gated on the real-VPS acceptance test).

## #2 — X-Forwarded-For trusted unconditionally (clientIP spoofing)

- **Evidence:** `clientIP` in `apps/api/internal/httpapi/handlers.go`
  returned the first `X-Forwarded-For` hop from any peer. It feeds rate
  limiting (`ratelimit.go`), session IPs (`server.go` issueSession),
  node public IP (agent register + hub connect) and access logs — so a
  direct attacker could rotate XFF to bypass auth rate limits and forge
  session/node IPs.
- **Fix:**
  - New `TRUSTED_PROXIES` env (comma-separated IPs/CIDRs, parsed in
    `internal/config.ParseTrustedProxies`). **Default trusts nobody**:
    XFF is ignored and the TCP peer (`RemoteAddr`) is the client IP.
    An invalid value fails closed (logged, nobody trusted).
  - XFF is honoured only when the immediate peer is trusted; the chain
    is then walked right-to-left skipping trusted hops, so entries a
    client prepended cannot change the result. Malformed XFF is ignored.
  - All call sites now use `Server.clientIP` (`internal/httpapi/clientip.go`).
  - `docker-compose.prod.yml`: Caddy is pinned to `172.28.0.2` on a
    dedicated `proxy` network (API is not on the default network, so
    Caddy→API always arrives from that IP) and the API gets
    `TRUSTED_PROXIES=${TRUSTED_PROXIES:-172.28.0.2/32}`. Postgres/Redis
    moved to a `backend` network. Documented in `.env.example` /
    `.env.production.example`. If `172.28.0.0/24` collides with a host
    network, change subnet + Caddy IP + `TRUSTED_PROXIES` together.
- **Tests:** `clientip_test.go` (spoofed XFF from untrusted peer ignored;
  trusted proxy yields real client incl. prepended-spoof, multi-hop,
  malformed, IPv6 cases; auth rate limit trips despite rotating XFF) and
  `config_test.go` (parser). `go vet` + `go test ./...` in `apps/api`.
- **Remaining unverified:** the compose topology has not run on a real
  VPS (no deployment yet); Caddy's actual source IP and XFF behaviour
  must be confirmed in the acceptance test (check access-log `ip=` is
  the browser/agent IP, not `172.28.0.2`). Compose file was YAML-parsed
  only, not `docker compose up`-tested.

## #3 — Plan VPS limit not enforced at agent registration

- **Evidence:** the node limit was checked only when minting a join
  token (`handleCreateJoinToken`); `handleAgentRegister` consumed the
  token and created the node with no re-check. A Free user (1 node)
  could mint several tokens at 0 nodes and connect several VPS.
  App creation had the same shape: count check, then create — a race
  under concurrent requests.
- **Fix:**
  - New store operation `RegisterNodeFromJoinToken`: one atomic unit
    (memory: single lock; Postgres: one transaction locking the token
    row and the owner row) that validates the token, re-checks account
    suspension and the owner's current plan node limit, consumes the
    token and inserts the node. Over-limit/suspended rejection returns
    `403 plan_limit_exceeded` / `account_suspended` **without burning
    the token** — the same install command works after an upgrade,
    node removal or unsuspension. Rejections are audited
    (`agent.register_plan_limit`).
  - App creation now uses `CreateServerWithinLimit` (memory: count +
    insert under one lock; Postgres: owner-row lock + count + insert
    in one transaction, reusing the existing server/allocation insert).
    The handler's early check stays for a fast clear error; the store
    check is the one that cannot be raced. A plan change mid-request
    can still make the *passed-in* server limit one step stale — the
    owner-row lock serializes it against the plan update, and the
    worst case is one app over/under at the exact downgrade instant;
    node registration resolves the plan inside the transaction and
    does not have this window.
- **Tests:** `httpapi/planlimit_test.go` (Free user mints 3 tokens at
  0 nodes → 1st registers, 2nd `403 plan_limit_exceeded`, same token
  registers after upgrade to Pro, consumed-token reuse still 401);
  `store/planlimit_test.go` (token not burned at store level;
  concurrent app creates stop exactly at the limit; concurrent node
  registrations for a Free owner produce exactly 1 node), run with
  `-race`. Full `go vet` + `go test ./...`.
- **Remaining unverified:** the Postgres transaction paths have not run
  against a live PostgreSQL in this environment (existing
  `postgres_test.go` coverage is whatever it already was; no DB was
  available here) — they must be exercised in the real-VPS acceptance
  test, including two simultaneous registrations. SQL was reviewed
  against the migration schema (token/user/plan/node columns).

## #4 — Payment amount/currency not strictly verified; Stripe unpaid hole

- **Evidence:** `verifyAndApply` skipped the amount check when the
  gateway reported `0` and never checked currency; the Stripe webhook
  treated `checkout.session.completed` with `status="complete"` as paid
  regardless of `payment_status`, so a delayed/async payment method
  (complete + `payment_status="unpaid"`) granted the plan for free.
  bKash verification hardcoded `Currency: "BDT"` instead of reporting
  what bKash returned.
- **Fix:**
  - `verifyAndApply` now requires amount present, `> 0` and exactly
    equal to the invoice amount, and currency present and exactly
    equal (case-insensitive) to the invoice currency. Any mismatch is
    audited (`billing.amount_mismatch` / `billing.currency_mismatch`),
    logged, and rejected; the payment stays pending so a corrected
    event can still apply.
  - Stripe granting is per event type: `checkout.session.completed`
    and `checkout.session.async_payment_succeeded` grant only when
    `payment_status="paid"`; `invoice.paid` only when
    `status="paid"` (amount from `amount_paid`);
    `payment_intent.succeeded` only when `status="succeeded"` (amount
    from `amount_received`). Completed-but-unpaid sessions grant
    nothing, fail nothing (async success may still arrive) and are
    audited (`billing.stripe_unpaid_complete`).
    `checkout.session.async_payment_failed` (and the other failure
    events) mark the payment failed with no grant.
  - bKash reports the currency bKash actually returns (query, falling
    back to execute); if it returns none or a non-BDT currency, the
    strict check rejects. Amount parse failure yields 0 → rejected.
  - Nagad's verify response does not reliably carry a currency, and
    the integration is BDT-only by construction (checkout pins
    `currencyCode "050"`), so it reports BDT unless Nagad explicitly
    returns a different currency/code, which then mismatches and is
    rejected. Its amount is strictly checked like every gateway.
  - Mock gateway (dev/test only, disabled in production) echoes the
    payment record's amount+currency so the strict path still runs.
  - Admin "mark paid" for manual payments intentionally bypasses
    `verifyAndApply`: it is an admin confirming money received outside
    the panel, with amount/currency copied from the invoice and an
    audit entry (`admin.invoice_marked_paid`).
- **Tests:** `httpapi/billing_verify_test.go` with signed fake Stripe
  webhooks (unpaid complete grants nothing and leaves payment pending;
  async succeeded then grants; async failed grants nothing and fails
  the payment; zero amount, wrong amount and currency mismatch all
  rejected) plus a direct `verifyAndApply` table (correct applies;
  zero/missing amount, amount mismatch, currency mismatch, missing
  currency, not-paid all rejected) — the same gate the bKash/Nagad
  callbacks go through. Existing mock-checkout and Stripe
  signature/replay tests still pass. Full `go vet` + `go test ./...`.
- **Remaining unverified:** no live/sandbox merchant accounts exist
  yet, so real Stripe/bKash/Nagad payloads are unconfirmed — in
  particular whether bKash's payment-status response always carries
  `currency` (if it does not, bKash payments will fail closed with a
  `billing.currency_mismatch` audit entry and this must be revisited
  with the real sandbox response), and Nagad's verify field set.
  Stripe eligibility for a Bangladesh-based owner is still unverified
  (see docs/PHASE4.md).

## #5 — Session tokens in WebSocket URLs; Origin check disabled

- **Evidence:** `apps/web/lib/api.ts` put the long-lived session token in
  the console/terminal socket URL (`?token=...`, leaking into proxy/access
  logs and history); `handleServerConsoleWS` (`hub.go`) and
  `handleTerminalWS` (`phase3.go`) promoted that query token to a Bearer
  header; the shared `wsUpgrader.CheckOrigin` returned `true` for every
  socket, browser and agent alike. Production compose also set the unused
  `CORS_ALLOWED_ORIGINS` instead of `WEB_ORIGIN`, so the panel origin was
  never actually configured there.
- **Fix:**
  - New authenticated `POST /api/v1/ws-ticket {purpose: console|terminal,
    server_id}` returns a 60-second, single-purpose, single-use ticket
    bound to (user, purpose, server); only its SHA-256 hash is kept, in
    process memory (`httpapi/wsticket.go`). A ticket presented for the
    wrong purpose/server or after expiry is burned, not just rejected.
    **Multi-instance limitation:** tickets are consumed by the instance
    that issued them; with several API replicas a ticket may land on the
    wrong instance and be rejected (client refetches and retries) — move
    the store to Redis/Postgres before scaling past one API instance.
  - Browser console/terminal sockets now require `?ticket=` plus an
    allowed Origin. `?token=` (session token in the URL) is rejected
    outright, and neither the Bearer header nor the session cookie
    substitutes for a ticket. Suspended users' tickets are rejected.
  - Origin allowlist = `WEB_ORIGIN` (now comma-separated;
    `CORS_ALLOWED_ORIGINS` accepted as a legacy alias in `config.Load`)
    plus the `PANEL_PUBLIC_URL` origin, applied to browser sockets
    (checked before the ticket is consumed, so a 403 does not burn it)
    and to CORS. With nothing configured (hand-built config only; `Load`
    defaults `WEB_ORIGIN`) same-host origins are allowed and startup logs
    the dev fallback. An absent Origin (non-browser client) still needs a
    valid ticket. The agent socket stays token-only and origin-agnostic
    (`agentWSUpgrader`).
  - Web client: `consoleSocketUrl` / `appConsoleSocketUrl` /
    `terminalSocketUrl` are async and fetch a fresh ticket per
    (re)connect (`fetchWsTicket`); the app-detail console and the
    terminal panel were updated accordingly. No session token appears in
    any web socket URL. `docker-compose.prod.yml` now sets `WEB_ORIGIN`;
    `.env.example` documents the comma list.
- **Tests:** `httpapi/wsticket_test.go` against a real `httptest` server —
  ticket issuance auth/purpose/ownership, allowed-Origin console connect
  (101), single-use reuse 401, missing ticket 401, session token in URL
  rejected on console+terminal (and as a fake ticket), disallowed Origin
  403 without burning the ticket, panel origin allowed, wrong
  purpose/server 401, expired ticket 401, terminal ticket + allowed
  Origin passing auth (503 agent-offline), agent socket reaching the
  token check (401) from a foreign Origin, and `AllowedOrigins` parsing.
  The existing fake-agent lifecycle test now dials the console with a
  ticket. `go vet` + `go test ./...` in `apps/api`; `npm run build` in
  `apps/web` (after `npm ci`; no `node_modules` was present).
- **Remaining unverified:** no live deployment, so the real
  Caddy→API Origin header and browser reconnect behaviour are unconfirmed
  until the real-VPS acceptance test. Ticket store is single-instance
  (above).

## #6 — Production starts on placeholder/missing secrets

- **Evidence:** `secrets.go` fell back to `plain:<base64>` obfuscation
  whenever `SECRET_ENCRYPTION_KEY` was unset (and on any crypto error);
  `cmd/api/main.go` silently used the in-memory store without
  `DATABASE_URL` and seeded the admin with whatever `ADMIN_PASSWORD` was
  set; `.env.production.example` ships `CHANGE_ME...` values with nothing
  stopping an operator from deploying them verbatim. `ADMIN_NAME` was set
  by compose/example but never read by the API.
- **Fix:**
  - New pure `config.Config.ValidateProduction()` (unit-tested, no
    process exit in the validator); `main` calls it first and
    `log.Fatalf`s with every problem named (variable names, never
    values). With `APP_ENV=production` (alias `prod`, so a near-miss
    cannot re-enable dev behaviour — the mock gateway uses the same
    `IsProduction()` check) startup is refused when: `DATABASE_URL` is
    unset; `SECRET_ENCRYPTION_KEY` is unset, a placeholder, or too weak
    (defined as <32 chars and not base64 decoding to ≥32 bytes — the key
    material is SHA-256(passphrase), so `openssl rand -hex 32` is the
    intended shape — or fewer than 8 distinct bytes however long);
    `ADMIN_EMAIL`/`ADMIN_PASSWORD` are set one-without-the-other, the
    email is a placeholder, or the password is a placeholder/common
    choice or fails the account password policy (now shared as
    `auth.ValidatePassword`); `BILLING_MOCK_ENABLED=true`; or any
    enumerated critical variable still contains a
    `CHANGE_ME`/`changeme`/`replace_me`/`example.com`-style placeholder
    (`DATABASE_URL`, admin vars, `WEB_ORIGIN`, panel/API URLs, SMTP,
    Stripe, bKash, Nagad, agent-CA and TLS vars,
    `MANUAL_PAYMENT_INSTRUCTIONS`). `POSTGRES_PASSWORD` is not an API
    variable; compose interpolates it into `DATABASE_URL`, where a
    placeholder is caught. Both admin vars unset stays allowed
    (already-seeded database). Development behaviour is unchanged.
  - `plain:` is unreachable in production at the crypto layer too, not
    just by the startup guard: `encryptSecret` now returns an error
    (signature changed; all callers — app secrets, TOTP enroll, storage/
    alert settings — surface it) instead of falling back, in every
    environment on crypto failure and in production when no key is set;
    `decryptSecret` rejects stored `plain:` values in production (the
    owner must re-enter that secret in Settings).
  - Startup log states `app_env=... secret_encryption=aes-256-gcm
    (SECRET_ENCRYPTION_KEY set)` (or the dev `plain:` fallback), never a
    secret value. `ADMIN_NAME` is now read and used for the seeded
    admin's display name. `.env.example`, `.env.production.example` and
    `docs/DEPLOY.md` document the enforcement.
- **Tests:** `config/production_test.go` — valid production config and
  dev configs accepted, base64 32-byte key accepted / all-zero rejected,
  and a refusal case per rule above (each error names its variable; a
  distinctive secret value never appears in the error), plus
  `EncryptionMode` log lines. `httpapi/secrets_test.go` — dev `plain:`
  round-trip unchanged, production encrypt-without-key and
  decrypt-`plain:` both error with no value produced, production with a
  key round-trips via `enc:v1:`. `go vet` + `go test ./...` +
  `go build ./...` in `apps/api`. Binary smoke: `APP_ENV=production`
  with no secrets exits 1 naming `DATABASE_URL` and
  `SECRET_ENCRYPTION_KEY`; with both set it logs the encryption mode and
  proceeds to store startup.
- **Remaining unverified:** no real production deployment exists yet, so
  the compose `.env.production` path (including `POSTGRES_PASSWORD`
  interpolation into `DATABASE_URL`) is unexercised end-to-end. An
  operator who previously ran production without a key will now be
  refused at startup and must set a key and re-enter any `plain:`
  secrets — intentional, but it is a breaking change for such a deploy.

## #7 — No password reset or change-password

- **Evidence:** no forgot/reset/change-password routes, pages or store
  operations existed; a user who lost their password (or wanted to rotate
  it) had no path at all. The Phase 5 `auth_tokens` table already
  existed with a `kind` column (migration `0006`, email verification),
  so reset tokens reuse it with `kind="password_reset"` — **no migration
  0007 was needed**.
- **Fix:**
  - `POST /api/v1/auth/forgot-password` — always the identical generic
    200 (`If an account exists for that email, a password reset link has
    been sent.`) for known, unknown and malformed emails; delivery runs
    off the request path so SMTP latency cannot leak existence. It is in
    the per-IP auth rate-limit bucket (with reset/change). A fresh
    request invalidates older reset tokens. Tokens are hashed
    (SHA-256), single-use and expire after 1 hour; the link is
    `{PANEL_PUBLIC_URL}/reset-password?token=...`, sent via the existing
    SMTP config. Without SMTP the link is logged in development only
    (the email-verification pattern); in production only the missing-SMTP
    misconfiguration is logged, never the link.
  - `POST /api/v1/auth/reset-password` — peeks at the token first so a
    password-policy failure (400) does not burn it, then atomically
    consumes it (reuse/expiry/wrong-kind → generic 400), updates the
    password hash, revokes **all** sessions, invalidates other reset
    links, clears the session cookie and audits `auth.password_reset`
    (requests audit `auth.password_reset_requested`).
  - `POST /api/v1/auth/change-password` — authenticated; requires the
    current password and, when 2FA is enabled, a TOTP or recovery code
    (`totp_required` / `invalid_totp`, same codes as login); enforces
    the password policy and rejects reusing the current password;
    revokes every *other* session (current stays logged in), invalidates
    outstanding reset links and audits `auth.password_changed` /
    `auth.password_change_failed`.
  - Store: new `PeekAuthToken`, `InvalidateAuthTokens`,
    `UpdateUserPassword` and `RevokeAllSessions(userID, exceptHash)` on
    both the memory and Postgres implementations.
  - Web: `/forgot-password` and `/reset-password` pages (confirm field,
    missing-token and expired-link states), a "Forgot your password?"
    link on `/login`, a Change-password form in Dashboard → Settings
    (authenticator/recovery code field shown when 2FA is on), and
    `forgotPassword` / `resetPassword` / `changePassword` in
    `apps/web/lib/api.ts`.
- **Tests:** `httpapi/password_test.go` — enumeration-safe identical
  responses with exactly one link logged for the known email,
  superseded-token rejection, weak-password rejection without burning
  the token, happy-path reset, token reuse rejection, all sessions
  revoked, old password dead / new password works, audit entry;
  expired/unknown/empty and email-verify-kind tokens rejected;
  change-password unauthenticated / wrong-current / weak / same-as-
  current rejected, happy path keeps the current session and revokes
  the other; TOTP-enabled change requires a valid code; forgot-password
  rate limiting (429). `go vet` + `go test ./...` + `go build ./...` in
  `apps/api`; `npm run build` in `apps/web` (new routes build).
  **Postgres was tested live** with the user-space PostgreSQL 16 in
  `~/workspace/.tools/pg` (copied to `/tmp`, run as `nobody` on port
  55432): `TestPostgresStoreLive` with `TEST_DATABASE_URL` applied
  migrations 0001–0006 to a fresh database and exercised the new store
  methods (peek/wrong-kind, password update, revoke-all-except-one,
  invalidate-then-consume fails) — PASS. That coverage now lives in the
  live test for future runs.
- **Remaining unverified:** real SMTP delivery (no mail server here; the
  dev-log path is what tests exercised) and the browser flow against a
  deployed panel. Reset does not require the email to be verified and
  does not clear 2FA — a user who lost both password and authenticator
  still needs an admin. The live-Postgres test is not idempotent on a
  reused database (it creates a fixed user), so run it on a fresh DB.

## #8 — Agent mTLS behind Caddy + token rotation/revocation

- **Evidence:** Caddy terminates TLS in the prod compose, so the agent
  client certificate never reached the API; cert-to-node binding only
  applied when the API terminated TLS itself, and the bearer token was
  the effective credential (docs/PHASE5.md said so). There was also no
  way to rotate/revoke a node's agent token. Separately, the agent
  replaced its TLS root pool with the panel *agent* CA, which would
  fail verification of the panel's own Let's Encrypt certificate.
- **Fix:**
  - `deploy/Caddyfile`: `tls client_auth { mode verify_if_given;
    trust_pool file {$AGENT_CA_CERT_FILE:/etc/caddy/agent-ca.pem} }`.
    Browsers without a certificate pass; an agent presenting one must
    chain to the panel CA or the handshake fails. The verified
    identity is forwarded as `X-Client-Cert-Subject` /
    `X-Client-Cert-Serial` (`header_up`, overwriting client copies).
    Compose mounts `${AGENT_CA_CERT_HOST_FILE:-./deploy/agent-ca.pem}`
    at that path; the committed `deploy/agent-ca.pem` is a placeholder
    CA cert (key discarded) so token-only installs still start.
    Enabling the API CA without mounting the matching CA cert for
    Caddy rejects certificated agents at the handshake — documented in
    `docs/DEPLOY.md` / `.env.production.example`.
  - API (`httpapi/agentauth.go`): one `authenticateAgent` for WS,
    heartbeat and cert-rotate. Direct peer cert (API-terminated TLS)
    or forwarded headers **only from `TRUSTED_PROXIES` peers**;
    middleware strips the headers from untrusted peers. When an
    identity is present, CN must equal the token's node ID and the
    serial must match the recorded serial (decimal from Caddy or hex
    direct, compared numerically); mismatch → 401 + audit
    `agent.cert_mismatch`. Absent identity = token-only mode, logged
    on connect (`auth=token-only` vs `auth=mtls-forwarded` /
    `auth=mtls-direct`) so it is never silent. Bearer token still
    required in every mode.
  - Owner token lifecycle: `POST /api/v1/nodes/{id}/agent-token/rotate`
    (and `/vps/` alias) — new token shown once, old hash replaced
    immediately, live hub connection dropped (`Hub.DisconnectAgent`),
    audit `agent.token_rotated`; instructions say to put the token in
    the agent state file and restart `zone-agent`, or re-join.
    `.../revoke` clears the hash (NULL in Postgres), drops the
    connection, marks the node offline + `agent_token_revoked` in the
    node list; agent auth stays blocked until rotate (un-revokes) or
    re-join. Non-owner → 404. Store: `UpdateNodeAgentToken`
    (memory + Postgres); empty-hash lookup guarded in both stores.
  - My VPS page: Rotate/Revoke buttons per VPS with confirm, new token
    shown once with instructions, revoked badge.
  - Agent: TLS root pool is now system roots **plus** the panel CA
    instead of the panel CA alone.
  - Docs truth: `docs/PHASE5.md`, `docs/DEPLOY.md`, README and env
    examples corrected (landing page made no mTLS claim).
- **Tests:** `httpapi/agentauth_test.go` — forwarded CN+decimal-serial
  match accepted from trusted proxy, CN mismatch and serial mismatch
  rejected (401), token-only via trusted proxy accepted, spoofed
  headers from untrusted peer ignored (valid token still works, bad
  token still 401), rotate kills old token immediately (heartbeat +
  cert-rotate) and new token works, revoke blocks auth + flags the
  node, rotate-after-revoke revives, non-owner 404, audit entries,
  subject/serial parsing units. `go vet`/`go test ./...`/`go build
  ./...` in `apps/api` and `apps/agent`; `npm run build` in
  `apps/web`.
- **Remaining unverified:** no real Caddy has run this — placeholder
  names/formats (`{http.request.tls.client.subject/serial}`), the
  placeholder-CA mount, and `auth=mtls-forwarded` in the API log must
  be confirmed in the real-VPS acceptance test. The agent presents
  its certificate only on the WSS channel (heartbeat/cert-rotate HTTP
  calls are token-only; binding applies whenever a cert is presented).
  Postgres `UpdateNodeAgentToken` SQL reviewed, not live-run here.

## #9 — Billing lifecycle: gateway refunds, dunning emails, VAT

- **Evidence:** admin refund only recorded a refund done elsewhere
  (no gateway API call, no refund reference captured on payments);
  no renewal/dunning emails existed; no VAT/tax on invoices.
- **Fix:**
  - **Refund references captured:** Stripe webhook stores
    `payment_intent` (or the intent id) and bKash/Nagad verification
    stores trxID/issuer ref in new `payments.gateway_payment_ref`
    (migration `0007`, embedded + `db/` copies).
  - **Gateway refunds:** `billing.Refunder` — Stripe
    `POST /v1/refunds` (payment_intent/charge, amount, metadata
    reason, `Idempotency-Key: refund-<payment>-<cumulative>`) and
    bKash `POST /tokenized/checkout/payment/refund`
    (paymentID+trxID+amount, from the documented shape following
    existing adapter patterns). Admin endpoint
    `POST /api/v1/admin/payments/{id}/refund {note, amount_minor?,
    manual?}` supports partial refunds; success records
    `refund_status=gateway_refunded`, gateway refund ref, amount,
    `refunded_at`, invoice → `refunded` on full refund, audit
    `admin.payment_refunded_gateway`. Gateway failure records
    `refund_failed`, leaves the payment paid, audits and returns 502
    (retryable). Repeat of a completed refund is an idempotent
    no-op. **Manual-labelled path:** Nagad/manual/mock, missing
    refund reference (pre-#9 payments), or `manual=true` record
    `manual_refund_recorded` with an explicit warning in the API
    response and admin UI — never presented as a gateway refund.
  - **Dunning emails:** scheduler tick sends `renewal_3d` (period
    ends ≤3d), `grace_started`, `downgrade_warning` (grace ends
    ≤2d) via SMTP; dedupe ledger `billing_reminders` keyed
    subscription+stage+period (recorded after successful send or
    dev log; send failure unrecorded → retried next tick). SMTP
    unset = dev log line, recorded so enabling SMTP later sends no
    stale backlog. Copy states renewal is manual re-checkout.
  - **VAT:** `VAT_RATE` percent env (default 0, clamped 0–100%)
    added on top of plan price at checkout + renewal invoice
    creation; invoice carries `subtotal_minor`/`tax_minor`/
    `tax_rate_bps` (total stays `amount_minor`, so gateway
    verification is unchanged), shown in invoice API + billing
    receipt. Existing invoices backfilled subtotal=total, tax=0,
    never repriced. Compose + env examples pass `VAT_RATE`.
  - **Auto-charge decision:** manual re-checkout for now; Stripe
    Subscriptions / bKash recurring are future work (documented in
    `docs/PHASE4.md` honest gaps).
- **Tests:** `httpapi/billing_lifecycle_test.go` — fake Stripe refund
  success (form + idempotency key asserted, invoice refunded,
  repeat is no-op with no second call), Stripe failure → 502 +
  payment still paid + `refund_failed`, retry succeeds; Nagad and
  legacy-Stripe (no reference) refunds labelled manual with warning;
  fake bKash grant+refund payload asserted; VAT math (15% of 59900,
  half-up rounding, zero-rate) + checkout invoice/payment totals +
  mock completion against VAT total + legacy invoice shape; dunning
  dedupe across ticks for all three stages and failing-mailer retry
  (fake mailer/clock via `billingTick(now)`). `go vet`/`go test
  ./...`/`go build ./...` in `apps/api`; `npm run build` in
  `apps/web`. **Postgres live:** user-space PG16 (copied to /tmp,
  run as nobody, port 55433) — `TestPostgresStoreLive` applied
  migrations 0001–0007 to a fresh DB and round-tripped VAT invoice,
  refund payment fields, reminder dedupe, and node agent-token
  revoke/rotate — PASS.
- **Remaining unverified:** no merchant accounts — Stripe refund and
  especially the bKash refund endpoint shape/status values are
  unverified against real sandbox/live APIs; real SMTP delivery
  untested (fake mailer + dev log only). Refund does not downgrade
  the subscription automatically (admin decides; invoice/payment
  state only). Stripe `charge.refunded` webhooks are not handled —
  refunds initiated in the Stripe dashboard must be recorded via
  the admin manual path.

## #10 — Large backups: S3 multipart, presigned + streamed download

- **Evidence:** S3 backup upload was a single PUT regardless of size;
  panel backup download buffered the whole archive base64 in the
  agent and was capped at 50MB (`files.MaxUploadBytes`); no presigned
  URLs. S3 errors were raw status+body with no error-code parsing.
- **Fix:**
  - **Multipart upload** (`apps/agent/internal/backup/s3.go`):
    `S3Config.Upload` uses single PUT up to one part, else multipart
    initiate → upload-part (per-part retry ×3 with backoff on
    network/5xx/429; 4xx credential errors fail fast) → complete
    (including S3's 200-with-embedded-`<Error>` case); any failure
    aborts the upload so parts are not orphaned/billed. Part size
    configurable (`part_size_bytes` in the payload /
    `OZ_S3_PART_SIZE_MB` on the agent; default 8 MiB; real S3 needs
    ≥5 MiB non-final parts). Unknown-size streams buffer the first
    part to choose PUT vs multipart. Backup create uses `Upload`.
  - **Clear S3 errors:** config validation up front (bucket/keys/
    endpoint URL), network failures name the endpoint, gateway XML
    errors surface as `s3 <op>: 403 Forbidden (InvalidAccessKeyId:
    ...)` in the backup record instead of an opaque body.
  - **Presigned GET:** agent client + panel both implement SigV4
    query signing. `GET .../backups/{id}/download` for S3 backups
    returns `{download_url, filename, size_bytes, expires_at}`
    (15 min; `?redirect=1` → 302) so the browser downloads straight
    from the bucket, uncapped.
  - **Streamed local download:** agent emits
    `backup_download_start` + `backup_chunk` events (512 KiB,
    base64, sequence-checked) + final result; the hub routes them to
    a per-command stream with backpressure (bounded buffer, client
    disconnect unblocks the agent loop); the panel relays bytes to
    the HTTP response with flush, `Content-Disposition` and
    `Content-Length` when known. No 50MB cap, no whole-file buffer
    on either side. Old agents replying with one `data_b64` result
    still work (their agent-side cap applies until upgraded); new
    agent + old panel is not supported (upgrade panel first).
  - Web: `startBackupDownload` handles both shapes (presigned URL
    navigation for S3, streamed blob save for local); the existing
    Backups panel Download button uses it.
- **Tests:** agent `backup/s3_test.go` against a fake S3 server —
  multipart initiate/4 parts reassemble byte-identical/complete XML
  with ETags, part retry after two 500s, abort-on-403 with
  `InvalidAccessKeyId` in the error and no complete call, small and
  unknown-size single-PUT paths, config validation messages,
  presigned URL shape/determinism. API
  `httpapi/backup_download_test.go` — fake agent streams 2.4MB in
  512KiB chunks through the real WS hub to an HTTP download
  (byte-identical, gzip content type, disposition, length); S3
  backup returns presigned URL JSON. `go vet`/`go test ./...`/
  `go build ./...` in `apps/agent` and `apps/api`; `npm run build`
  in `apps/web`.
- **Remaining unverified:** no real S3 bucket (AWS/R2/B2/MinIO) has
  exercised multipart/presign — ETag quoting, complete-response
  shapes and provider quirks need a real bucket. Restore of a
  >500MB backup is not testable here (extract streams, but
  disk/performance on a real VPS is unproven). Download has no
  resume/range support; an interrupted local download restarts.

## #11 — Team members / subusers (plan `subuser_limit` had no feature)

- **Evidence:** plans carried `subuser_limit` (Free 2 / Pro 10 / Team 50)
  and migration 0001 had a legacy per-server `subusers` table, but no
  store operations, routes or UI existed; every ownership check was
  `OwnerID != user.ID`.
- **Design (single-owner-account model):** nodes/apps still belong to
  one owner account. A team member is another panel account with a role
  over ALL of the owner's VPS/apps (no per-app scoping, no ownership
  transfer in v1):
  - **viewer** — read-only: list/detail (env values redacted), stats,
    metrics, console log stream (input refused), file list/read/
    download, backup/cron list.
  - **member** — viewer + operate: power, console input, terminal,
    file writes, backups create/restore/download, backup schedules,
    cron, domains, env, public port.
  - **admin** — member + create/delete apps on the owner's VPS, host
    tools (#12), team management for member/viewer only (cannot grant,
    change or remove admins).
  - **owner only** — billing (billing endpoints always act on the
    caller's own account, so a team role can never reach the owner's
    billing), join tokens, agent-token rotate/revoke, storage/alert
    settings, granting/removing admins, own password/2FA. There is no
    account-deletion endpoint.
  - Non-members get 404 for another account's resources; members with
    an insufficient role get `403 forbidden_role`.
- **Fix:**
  - Migration `0008_team_members.sql` (embedded + `db/migrations`
    copy): `team_members` (unique owner+user, role check) and
    `team_invites` (hashed token, expiry, accepted_at). The unused
    legacy `subusers` table is left as-is.
  - Store (`team.go` memory + `postgres_team.go`): invite creation and
    accept are atomic with the limit check (memory lock; Postgres
    owner-row lock). Invite limit counts members + pending invites;
    accept re-checks members against the owner's *current* plan.
    **Downgrade:** existing members keep access (no data loss); new
    invites and pending accepts are refused until under the limit, and
    a refused accept does not burn the link.
  - API (`httpapi/team.go`): `GET /team[?owner_id=]`,
    `GET /team/memberships`, `POST /team/invites` (email invite, hashed
    single-use 7-day token, SMTP-gated with dev-log like password
    reset; production without SMTP logs only the misconfiguration),
    `POST /team/invites/accept` (must be logged in with the invited
    email; wrong email/expired/reuse rejected without burning on
    wrong-email/limit), `DELETE /team/invites/{id}`,
    `PUT/DELETE /team/members/{id}` (self-remove = leave). Central
    helpers `teamRole` / `accessibleServer` / `accessibleNode` /
    `requireRole` applied across nodes/apps/console/terminal/files/
    backups/domains/env/cron/metrics; WS ticket issuance gates console
    at viewer and terminal at member, and both sockets re-check.
    Backup/cron/schedule records created by members are owned by the
    account owner (owner's S3 settings + plan limits apply). List
    endpoints include shared VPS/apps marked `shared` + `role`;
    `/me` usage gains `subusers`/`subuser_limit`.
  - Web: Settings → Team section (invite/list/role/remove, pending
    invites, memberships + leave) and `/accept-invite` page.
- **Tests:** `httpapi/team_test.go` — invite/accept, wrong-email (not
  burned), reuse, duplicate, expired; Free limit at invite (pending
  counts), upgrade→4 members→downgrade keeps members and blocks
  invites, over-limit accept refused then same link works after
  upgrade; viewer read-only gates (power/env/files-write/backups/cron/
  domains/delete/team 403, env redacted, shared marking, console
  ticket yes / terminal ticket no), member operates (power passes
  authz) but cannot delete/team/billing-of-owner (own Free billing
  shown), admin manages member/viewer but cannot grant admin,
  agent-token rotate owner-only, non-member 404, promotion/removal
  take effect immediately. Live Postgres 16 (user-space, /tmp):
  `TestPostgresStoreLive` with `TEST_DATABASE_URL` applied 0001–0008
  and round-tripped invite/accept/role/delete. `go vet` + full
  `go test ./...` in `apps/api`; `npm run build` in `apps/web`
  (new `/accept-invite` route).
- **Remaining unverified:** real SMTP delivery of invite mail; team
  behaviour on a live deployment with a real agent (member power/
  terminal against a real VPS is covered only to the authz boundary
  here). Per-app scoping and ownership transfer are deliberate v1
  non-goals.

## #12 — Host tools (host exec, firewall, SSH keys)

- **Evidence:** the panel could only operate inside app containers
  (terminal/files/cron); there was no host command exec, no firewall
  management and no SSH key management, and no per-node opt-in concept.
- **Fix:**
  - **Opt-in + authz:** migration `0009_host_tools.sql` adds
    `nodes.host_tools_enabled` (default off). Only the owner can toggle
    it (`PUT /vps/{id}/host`, team admins get 404). All host actions
    require owner/admin team role (#11; member/viewer 403, non-member
    404) AND the opt-in (`403 host_tools_disabled`), and every
    exec/firewall/SSH-key action is audited with the actor
    (`host.exec` includes the command, truncated at 500 chars;
    SSH-key audit records type+comment/fingerprint, never key bodies).
  - **(a) Host exec:** `POST /vps/{id}/host/exec` → agent action
    `host_exec`. **Non-PTY command exec, labelled as such** in API
    (`pty:false`, `mode:"command (non-PTY)"`) and UI — no stdin/job
    control; the existing container PTY terminal is unchanged. Runs
    `sh -c` as the agent user (root on the standard install), timeout
    default 30s / max 120s, combined output capped at 256 KiB with a
    truncation marker (the cap writer deliberately avoids embedding
    `bytes.Buffer`, whose promoted `ReadFrom` would bypass the cap).
  - **(b) Firewall:** `GET /host/firewall`,
    `POST|DELETE /host/firewall/rules`. Agent detects ufw → nftables →
    iptables. **Allow rules only** (port/proto/source IP-or-CIDR):
    deny/drop is refused at the API before the agent sees it and is
    not representable in the agent API. Lockout protection on remove:
    the SSH allow (port detected from `sshd_config`, default 22) can
    never be removed, and 80/443 cannot be removed while Caddy is
    running (`pgrep -x caddy`). ufw uses `ufw allow/delete allow …
    comment omeluvo-zone`; iptables checks `-C` before `-A` and
    deletes with `-D`; nftables only manages an existing
    `table inet filter` input chain (refuses to invent a ruleset) and
    deletes by handle from `nft -a list ruleset`. No backend →
    `backend:"none"`, read-only note.
  - **(c) SSH keys:** `GET|POST|DELETE /host/ssh-keys` over the agent
    user's `~/.ssh/authorized_keys` (`OZ_SSH_AUTHORIZED_KEYS`
    override). Public keys only: type allowlist (ed25519/rsa/ecdsa/sk-*),
    base64 body validated, private keys and options-prefixed lines
    rejected, SHA256 fingerprint shown (ssh-keygen format), duplicates
    refused, file written `0600` (`.ssh` `0700`), removal by
    fingerprint preserving other lines (comments/hand-added keys)
    byte-for-byte.
  - Agent: new `internal/hosttools` package behind a `Runner`
    abstraction (real `os/exec` runner + fake in tests); channel
    actions `host_exec`, `host_firewall_list/add/remove`,
    `host_ssh_keys_list`, `host_ssh_key_add/remove`.
  - Web: Host tools panel on each VPS card (opt-in toggle for owner,
    exec box, firewall list/allow/remove, SSH key list/add/remove;
    shared badge on team VPS).
- **Tests:** agent `hosttools_test.go` with fake runner + temp HOME —
  exec result/timeout/output-cap (real runner), ufw list/add command
  shape, SSH-port and Caddy lockout guards (guarded remove runs no
  command), custom sshd port, rule validation, iptables `-C`/`-A`,
  nftables no-table refusal and delete-by-handle, no-backend state,
  SSH key add/list/remove, duplicate/private/options rejection, file
  mode, comment preservation. API `host_test.go` with fake agent —
  disabled opt-in 403 code, admin toggle 404, member/viewer 403 on
  all host actions, owner+admin exec labelled non-PTY, deny refused
  before reaching the agent, firewall/SSH round trips, audit entries,
  disable re-blocks. Live Postgres 16: migration 0009 + opt-in
  round-trip in `TestPostgresStoreLive`. `go vet`/`go test ./...`/
  `go build ./...` in api+agent; `npm run build` in web.
- **Remaining unverified:** **no real host has run this** — ufw/nft/
  iptables command behaviour, sshd_config shapes, Caddy detection and
  authorized_keys on a real VPS (incl. SELinux/AppArmor, non-root
  agent user, ufw inactive-but-installed) all need the real-VPS
  acceptance test. Firewall rules added via iptables/nft are not
  persisted across reboot by us (ufw persists its own); document for
  users or add persistence later. Host exec is non-PTY by design.

## #13 Node.js git deploy + readiness + per-service status

- The Node.js catalog app is no longer a placeholder server: creating
  one requires git config (repo URL, branch, build command, start
  command, port). **Public repositories only in v1** — no git token is
  accepted or stored anywhere, so private repos fail clone with a clear
  deployment error. Repo URLs are validated https-only, credential-free,
  and SSRF-guarded (localhost/.local/.internal, private/loopback/
  link-local IP literals, and hostnames resolving to any non-public
  address are rejected).
- Deploy flow: deployment record (`running`) → agent `git_deploy`
  (shallow clone with a clear "git is not installed on the VPS" error,
  repo Dockerfile if present else a generated `node:20-alpine`
  Dockerfile: `npm ci --omit=dev || npm install --omit=dev`, optional
  build command, `PORT` env, start command; build context tar skips
  `.git`/`node_modules`, 200 MB cap; clone 5 min / build 15 min
  timeouts) → stack recreate with the built image `oz-git-<id>:latest`.
  Build log lines stream to the app console as `[deploy] …` and are
  stored capped (64 KiB) on the deployment record with commit SHA.
  `POST /apps/{id}/redeploy` (member+), `GET /apps/{id}/deployments`
  (viewer+), `PUT /apps/{id}/git` (member+, takes effect on redeploy).
  Migration `0010_git_deploy.sql` (both copies): git columns +
  `status_reason` on servers, `degraded` status, `deployments` table;
  memory + Postgres store.
- Readiness: on stack create and start/restart the agent waits for each
  dependency (Docker health `healthy` passes, `unhealthy` fails, else
  TCP connect to the container IP:port; DB ports inferred
  3306/5432/6379/27017 when unset) before starting dependents, and for
  the main service before reporting `online`. Timeout (90 s, 2 s poll)
  reports the new `degraded` status with a human reason persisted as
  `status_reason` and shown in the UI; containers stay running.
- Per-service status/stats: `GET /apps/{id}/services` (viewer+) asks
  the agent (`service_status`: name/image/main/status/health/ready/
  container port/depends_on/stats per service), falling back to the
  configured service list with `agent_online:false`. App detail JSON
  carries `git`, `status_reason`, and configured `services`; the app
  page renders the services table + git config + redeploy + deployment
  history with build logs (`GitDeployPanel`), and the create wizard
  collects git config for Node.js apps.
- Tests: agent fake-git/fake-Docker deploy (generated Dockerfile in tar
  context, node_modules excluded, clone-failure and missing-git
  errors), readiness degraded + service status; API URL validation
  table (http/credentials/localhost/private IPs/private-resolving
  hostnames/branch/port/command), fake-agent create→deploy→degraded→
  redeploy→online flow with deployment records and services endpoint;
  live Postgres 16 migration 0010 + git/degraded/deployment round-trip.
  API + agent `go vet`/`go test ./...`/build and web `npm run build`
  pass.
- Unverified: no real git clone, Docker build, or readiness wait has
  run on a real VPS (needs the real-VPS acceptance test, incl. git
  presence on the host and apps that take >90 s to listen). Limits:
  public repos only; no build cache management (old `oz-git-*` images
  accumulate); build/start commands run as root in the build container
  per the generated Dockerfile; readiness TCP check can pass for an app
  that accepts connections before it is truly ready.

## #14 Docs / copy / Redis / CI audit

- README refreshed to reality: Phase 5 + audit fixes #11-#13 reflected
  in the Built list (team members, host tools, git deploy), the stale
  "no host terminal/firewall/team members yet", "no email verification
  or 2FA (Phase 5)", "install-agent.sh not served" and "secrets
  plaintext" stubbed items removed, migrations list extended to 0010,
  roadmap/next-steps updated to the real-VPS acceptance gate.
  Password hashing claim corrected: PBKDF2-HMAC-SHA256, 210k
  iterations (`apps/api/internal/auth`), not bcrypt/argon2. (The
  `0001_init.sql` column comment still says bcrypt/argon2 — left
  untouched because applied migrations are immutable history.)
- Register page: placeholder said "At least 8 characters" while the
  policy is 10+ chars with letters and numbers
  (`auth.ValidatePassword`); placeholder and hint now both say so.
- Redis removed from panel infrastructure: the API never used it (no
  client, no config). Removed the service, `REDIS_URL`, depends_on and
  volume from `docker-compose.prod.yml` and `docker-compose.yml`, the
  `.env.example` entry, and references in README, `docs/DEPLOY.md`,
  `docs/PHASE5.md` and the Makefile. Remaining "redis" mentions are
  the customer-facing Redis catalog app (kept), historical phase notes
  (PHASE0/PHASE1), and this file. Verified: both compose files parse
  as YAML with services postgres/api/web (+caddy in prod); grep finds
  no redis in compose/env/Makefile.
- CI (`.github/workflows/ci.yml`, local only): added `govulncheck
  ./...` for API + agent and `npm audit --audit-level=high` for web.
  **Not pushed** — the GitHub App lacks workflows permission, so the
  owner must add/commit workflow files manually or grant the
  permission before these checks run on GitHub.
- Verified: compose + CI YAML parse, web `npm run build` passes,
  grep evidence above. No Go code changed in #14.

## Issue → commit mapping (#2–#14)

All on branch `fix-audit-issues` (local; not pushed/merged by the
fixing agent — owner merges after review).

| Issue | Commit | Summary |
|-------|--------|---------|
| #2 | `8d3a609` | Only honour X-Forwarded-For from TRUSTED_PROXIES |
| #3 | `32364f7` | Enforce plan node limit at agent registration, atomic app limit |
| #4 | `b048724` | Strict amount+currency payment verification, Stripe unpaid hole |
| #5 | `8e5a23e` | WS tickets instead of session tokens in URLs, Origin allowlist |
| #6 | `6cb9b50` | Production fail-fast on placeholder/missing secrets |
| #7 | `ebedb15` | Password reset and change-password flows |
| #8 | `7b6eabd` | Agent mTLS behind Caddy, token rotate/revoke |
| #9 | `ad8401c` | Gateway refunds, dunning emails, VAT |
| #10 | `8954e08` | S3 multipart backups, presigned and streamed download |
| #11 | `48d00ea` | Team members/subusers with roles and plan limit |
| #12 | `86bfafa` | Host tools: exec, firewall allow rules, SSH keys |
| #13 | `f5d11fc` | Node.js git deploy, readiness, per-service status |
| #14 | `54ee771` | Docs/copy refresh, remove Redis, CI vuln checks |

(#1 was the audit itself / real-VPS acceptance gate, tracked in
`docs/DEPLOY.md` — no code commit.)
