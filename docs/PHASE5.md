# Phase 5 — Hardening + launch prep

Status: built on `phase-5-hardening-launch`. Launch **prep** only —
nothing deployed, no DNS/VPS/merchant account touched. Owner actions:
`docs/DEPLOY.md` + `docs/LAUNCH-CHECKLIST.md`.

## What shipped

### Agent install + releases
- `scripts/install-agent.sh` — idempotent installer: OS check (Ubuntu
  22.04/24.04, Debian 12), Docker from the official apt repo if missing,
  agent binary from GitHub Releases (`--version`/`--binary-url`
  overrides), optional `--checksum` SHA-256 verify, `/etc/omeluvo-zone/
  agent.env` (0600), `zone-agent` systemd unit, `--uninstall`/`--purge`,
  `--dry-run`. Re-running upgrades in place and keeps the credential.
- API serves it at `GET /install-agent.sh` with the panel URL templated
  (embedded copy kept byte-identical by test). Join command in the UI
  was already the curl form; now the URL actually resolves.
- `scripts/build-agent-release.sh` — linux amd64/arm64, version via
  ldflags, `sha256sums.txt`.
- GitHub Actions: `ci.yml` (Go vet/test/build both modules, script
  `bash -n` + dry-run, web `npm ci` + build) and `release.yml`
  (tag `v*` → build + publish release assets).

### Security hardening
- **App secrets encrypted at rest**: generated secrets stored
  AES-256-GCM (`enc:v1:`) under `SECRET_ENCRYPTION_KEY`; decrypted only
  when resolving a stack spec or showing one-time credentials. Startup
  sweep re-encrypts legacy plaintext rows (migration path). Without the
  key the Phase 3 `plain:` obfuscation fallback applies — production
  must set the key.
- **TOTP 2FA**: enroll (secret stored encrypted, pending until proven)
  → verify → 8 one-time recovery codes (SHA-256 hashed, consumed on
  use). Login returns `401 totp_required` / `invalid_totp`; recovery
  code accepted instead of TOTP. Disable needs password + code.
  Settings UI + login step included.
- **Email verification**: hashed, 24h, single-use tokens; link emailed
  via SMTP when configured, logged in dev. Not login-blocking (banner
  state in Settings); admin seed is pre-verified.
- **Password policy**: 10+ chars, letters + numbers, not the email
  name. Existing passwords unaffected.
- **Sessions**: IP + user-agent recorded; list + revoke in Settings.
- **Rate limiting**: auth endpoints + agent register 30/min/IP,
  join-token per user, API 600/min/IP (config-tunable, `429
  rate_limited` + `Retry-After`).
- **Headers/cookies**: nosniff, frame-deny, no-referrer, deny-all CSP
  (API serves JSON), Permissions-Policy, HSTS on HTTPS; session cookie
  HttpOnly + SameSite=Lax + Secure on HTTPS panels.
- **Agent mTLS**: panel CA (`AGENT_CA_CERT_PEM`/`AGENT_CA_KEY_PEM` or
  files) issues an ECDSA client certificate at registration (CN/URI =
  node ID, 1-year), recorded in `nodes.cert_serial/cert_expires_at`.
  Agent stores it in its 0600 state file, presents it on WSS, rotates
  via `POST /api/v1/agent/cert/rotate` when <30 days remain. Presented
  certs must match the token's node. **Token fallback**: no CA
  configured → token-only auth, rotate returns 503. Migration `0006`.
  **Behind Caddy (audit #8 fix):** `deploy/Caddyfile` now runs
  `tls client_auth { mode verify_if_given; trust_pool file
  {$AGENT_CA_CERT_FILE} }` — browsers without a certificate pass,
  agents presenting one must chain to the panel CA — and forwards the
  verified identity as `X-Client-Cert-Subject`/`X-Client-Cert-Serial`.
  The API honours those headers **only from `TRUSTED_PROXIES`** peers
  (stripped otherwise) and enforces CN = node ID + recorded serial.
  No certificate presented = token-only mode, logged on connect as
  `auth=token-only` (vs `auth=mtls-forwarded` / `auth=mtls-direct`).
  The bearer token is still required in every mode; the certificate
  is a second factor. Owners can rotate/revoke a node's agent token
  (`POST /api/v1/nodes/{id}/agent-token/rotate|revoke`, My VPS page):
  rotation shows the new token once, kills the old one immediately
  and drops the live connection; revocation blocks agent auth until
  rotate/re-join. Operator must mount the real CA cert for Caddy
  (`AGENT_CA_CERT_HOST_FILE`, see `docs/DEPLOY.md`) — the committed
  `deploy/agent-ca.pem` is a placeholder for token-only installs.
- **Observability**: deep `/healthz` (store ping, version, uptime,
  mTLS flag; 503 when degraded), structured access log with request ID
  (no tokens/bodies), error codes reviewed (`rate_limited`,
  `totp_required`, `invalid_totp`, `mtls_not_configured`,
  `invalid_token` join the existing set). Graceful shutdown already
  existed; verified live (SIGTERM drains, exit 0).

### Landing + copy
- Web root is now a VPS-panel marketing landing (features, catalog,
  draft pricing labelled as draft, FAQ, install command) with SEO /
  OpenGraph metadata; login/register/settings game/node wording gone;
  `/verify-email` page added.

### Production prep
- `docker-compose.prod.yml` (Caddy 80/443 only published port; api/web/
  postgres internal; healthchecks; restart policies; required
  secrets fail fast), `deploy/Caddyfile` (`/api/*`, `/install-agent.sh`,
  `/healthz` → API; rest → web), `.env.production.example`,
  `scripts/backup-panel-db.sh` (pg_dump + gzip + retention + dry-run),
  API Dockerfile now copies `go.sum`, web `public/` placeholder added.
- `docs/DEPLOY.md` (VPS/DNS/env/compose/admin/CA generation/backup/
  restore + first real-VPS acceptance gate) and
  `docs/LAUNCH-CHECKLIST.md` (merchants, prices, ToS/privacy/refund
  outlines, support, open decisions).

## Dependency audit notes
- API: `gorilla/websocket v1.5.3`, `jackc/pgx/v5 v5.7.2` (+ jackc
  helpers), `golang.org/x/*` transitives; test-only testify. Agent:
  `gorilla/websocket` only. All actively maintained; no known-critical
  pins. `govulncheck` not available in the build VM — run it in CI
  before launch.
- Web: Next.js 15.5.31 / React (see `package-lock.json`). `npm audit`
  was blocked by the build VM's registry policy (403 policy_denied) —
  run `npm audit` from a normal network before launch.

## Evidence
- Go vet/test/build green both modules; new tests: install script sync
  + serving, password policy, 2FA enroll/login/recovery/disable, email
  verify + reuse rejection, session list/revoke, secret encryption
  round-trip + plaintext migration sweep, rate-limit 429, security
  headers + deep health, mTLS issuance (cert verifies against CA, CN =
  node) + rotation + no-CA 503.
- Install script `bash -n` + `--dry-run` (Ubuntu 24.04 detected, full
  plan printed, nothing changed); release build amd64+arm64 with
  checksums; compose + workflow YAML parsed.
- Next build green (landing, verify-email, settings routes included).
- Live E2E against the built API binary: register → 2FA enroll/verify →
  login blocked without code → login with TOTP → recovery-code login →
  install script served → SIGTERM graceful exit. (Exact transcript in
  the phase report.)

## Still unverified / owner actions
- Real Docker daemon, Caddy/Let's Encrypt, app boots, S3, payment
  gateways: unchanged from Phase 4 — first real VPS + sandbox runs
  (acceptance gate in `docs/DEPLOY.md` §6).
- Install script never run on a real VPS (dry-run only); GitHub release
  not published yet (tag `v0.6.0` after merge); CI workflows not yet
  run on GitHub.
- Compose stack never `up` (no Docker in build VM) — YAML parsed only.
- mTLS over a real TLS-terminating proxy: the Caddy
  `client_auth verify_if_given` + forwarded-identity path (audit #8)
  is implemented and unit-tested at the API boundary, but has never
  run against a real Caddy — placeholder names
  (`{http.request.tls.client.subject/serial}`), subject/serial
  formats and the placeholder-CA mount must be confirmed in the
  acceptance test (API log must show `auth=mtls-forwarded` for an
  agent with a certificate, `auth=token-only` without one). Until
  then, treat the bearer credential as the effective agent credential.
- Merchant accounts, Stripe BD eligibility, final prices, legal pages,
  support email, SMTP, DNS, panel VPS: `docs/LAUNCH-CHECKLIST.md`.
