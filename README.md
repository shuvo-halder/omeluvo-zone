# Omeluvo Zone

**BYOS VPS management panel + one-click app store** — customers connect
their own VPS and manage it from one panel: install apps (WordPress, n8n,
Nextcloud, …) in one click, attach domains with automatic HTTPS, run
databases, backups and monitoring — no SSH needed. Omeluvo Zone does
**not** sell hosting: everything runs on the VPS the customer already
owns or rents. Bangladesh-first: Bangla support and bKash/Nagad payment.
Full plan: [`docs/ROADMAP.md`](docs/ROADMAP.md).

- Panel: <https://zone.omeluvo.online> (landing + panel in `apps/web`;
  production deploy prep in `docs/DEPLOY.md` — not deployed yet)
- Model: freemium — limits are on VPS / apps / team members, not on the
  customer's own hardware
- Payments (Phase 4): bKash / Nagad in BDT, Stripe in USD, manual fallback.
  Gateway code is config-gated by env; no real merchant credentials yet.

| Plan | Price (draft) | VPS | Apps | Team members |
|------|---------------|-------|---------|----------|
| Free | $0 | 1 | 3 | 2 |
| Pro  | $4.99/mo · 599 BDT/mo | 3 | 15 | 10 |
| Team | $12.99/mo · 1499 BDT/mo | 10 | 50 | 50 |

> Pro/Team prices are drafts, not yet approved for launch.

## Architecture

```
                        ┌─────────────────────────────────────────┐
                        │          Omeluvo Zone panel             │
  Customer browser ───► │  apps/web  (Next.js, :3000)             │
                        │      │  NEXT_PUBLIC_API_URL             │
                        │      ▼                                  │
                        │  apps/api  (Go, :8080)  ──► PostgreSQL 16│
                        └──────┼──────────────────────────────────┘
                               │  join token (one-time, hashed)
                               │  agent token (hashed at rest)
                               │  WSS agent channel (mTLS optional)
              ┌────────────────┼────────────────┐
              ▼                ▼                ▼
        Customer VPS     Customer VPS     Customer VPS
        apps/agent       apps/agent       apps/agent
        (Go daemon)      (Go daemon)      (Go daemon)
              │
              ▼
        Docker containers  (apps / services / databases)
        reverse proxy + auto SSL, volumes, logs, files, backups
```

- **apps/api** — Go panel API. Auth, plans/limits, VPS nodes, apps, catalog templates,
  billing records, admin. PostgreSQL store when `DATABASE_URL` is set
  (migrations + seeds run at boot); in-memory fallback for dev/tests.
- **apps/agent** — Go daemon the customer installs on their own VPS. It joins
  with a one-time join token, holds an outbound WebSocket to the panel
  (heartbeat, commands, console/stats events) and controls Docker
  containers on that machine. The panel never logs into the VPS.
- **apps/web** — Next.js customer + admin panel (app wizard,
  live logs/console, power controls).
- **PostgreSQL 16** — system of record (schema in `db/migrations/`).
  There is no Redis: sessions, rate limits and queues are in-process /
  Postgres-backed (single API instance).

## Repo layout

```
omeluvo-zone/
├── README.md                  # this file
├── .env.example               # copy to .env, fill in locally (never commit .env)
├── Makefile                   # dev shortcuts: make help
├── docker-compose.yml         # postgres + api + web
├── apps/
│   ├── api/                   # Go panel API        (:8080)
│   ├── agent/                 # Go node agent       (runs on customer VPS)
│   └── web/                   # Next.js panel       (:3000)
├── db/
│   └── migrations/
│       ├── 0001_init.sql      # full PostgreSQL schema + plan seeds
│       ├── 0002_phase1.sql    # sessions.revoked_at, server env, Minecraft seed
│       ├── 0003_phase2.sql    # app catalog stacks, domains, secrets (Minecraft off)
│       ├── 0004_phase3.sql    # backups, metrics, alerts, cron
│       ├── 0005_phase4.sql    # billing, tickets, announcements
│       ├── 0006_phase5.sql    # 2FA, email verification, secret encryption
│       ├── 0007_billing_lifecycle.sql # audit fixes (see docs/FIXES.md)
│       ├── 0008_team_members.sql  # team invites/members + roles
│       ├── 0009_host_tools.sql    # per-VPS host-tools opt-in
│       └── 0010_git_deploy.sql    # git deploy config + deployments
└── docs/
    ├── ROADMAP.md             # product plan: VPS panel + one-click apps (pivot 2026-12-22)
    ├── PHASE0.md              # Phase 0 foundation notes
    ├── PHASE1.md              # Phase 1 vertical slice: what works, evidence, gaps
    ├── PHASE2.md              # Phase 2 VPS core: catalog, domains/Caddy, databases, gaps
    ├── PHASE3.md              # Phase 3 files/terminal/backups/monitoring/cron, gaps
    ├── PHASE4.md              # Phase 4 billing + admin, gateway setup, gaps
    ├── PHASE5.md              # Phase 5 hardening + launch prep, gaps
    ├── DEPLOY.md              # production deploy runbook + acceptance gate
    ├── FIXES.md               # audit fixes #2-#14: what changed, evidence, gaps
    └── LAUNCH-CHECKLIST.md    # owner actions: merchants, prices, legal
```

## Quickstart

### Docker Compose (everything)

```bash
cp .env.example .env        # optional for a first look — compose has defaults
docker compose up --build
```

- Web panel: <http://localhost:3000>
- API health: <http://localhost:8080/healthz>
- PostgreSQL: `localhost:5432` (schema auto-applied on first init from
  `db/migrations/`)

Stop with `docker compose down` (add `-v` to also delete the database volume).

### Local development (no Docker for the apps)

Prerequisites: Go 1.22+, Node.js 20+.

```bash
make api     # run the Go API on :8080
make web     # run the Next.js panel on :3000 (installs deps on first run if needed)
make agent   # run the node agent skeleton locally
make test    # go test ./... in apps/api and apps/agent
make help    # all targets
```

Postgres only, if you want it while running apps locally:

```bash
docker compose up -d postgres
```

### Environment variables

Copy `.env.example` to `.env`. Every variable has a local-dev default in
`docker-compose.yml`, so compose works without a `.env` file; set real values
before any deployment.

| Variable | Default (dev) | Purpose |
|----------|---------------|---------|
| `PORT` | `8080` | API listen port |
| `WEB_ORIGIN` | `http://localhost:3000` | Allowed CORS origin for the web panel |
| `PANEL_PUBLIC_URL` | `http://localhost:3000` | Public panel URL (links, join instructions) |
| `ADMIN_EMAIL` | `admin@example.com` | Seed admin account email |
| `ADMIN_PASSWORD` | *(placeholder)* | Seed admin password — **change before deploying** |
| `SESSION_TTL_HOURS` | `168` | Session lifetime (7 days) |
| `JOIN_TOKEN_TTL_MINUTES` | `30` | Node join-token lifetime |
| `DATABASE_URL` | `postgres://omeluvo:omeluvo@localhost:5432/omeluvo?sslmode=disable` | PostgreSQL DSN (Phase 1+) |
| `NEXT_PUBLIC_API_URL` | `http://localhost:8080` | API URL the browser calls (baked into web build) |
| `POSTGRES_USER` / `POSTGRES_PASSWORD` / `POSTGRES_DB` | `omeluvo` / `omeluvo` / `omeluvo` | Compose Postgres credentials |

## Status — Phase 5 + audit fixes #2-#14 (launch prep)

Register → connect your own VPS with the agent → install one-click apps
(WordPress, n8n, Nextcloud, Ghost, Uptime Kuma, static site, Node.js,
MySQL/PostgreSQL/Redis) or a custom Docker image → attach a domain for
automatic HTTPS via the on-VPS Caddy reverse proxy → live logs, power
controls, env editing, stats — with freemium plan limits enforced.
Databases are private by default with generated credentials shown once.
Phase 3 adds a confined file manager, container web terminal (xterm.js),
scheduled/manual backups (local or customer S3) with restore, monitoring
history with Telegram/email alerts, and per-app cron jobs. Phase 4 adds
subscriptions with 7-day grace + downgrade, numbered BDT/USD invoices,
Stripe/bKash/Nagad/manual/mock gateway adapters (config-gated; no real
merchant credentials yet), support tickets, announcements, suspension
enforcement, and a complete admin panel (KPIs/MRR, users, plans CRUD,
catalog toggle, payments, audit, settings). See
[`docs/PHASE4.md`](docs/PHASE4.md) for gateway setup steps. Phase 5 adds
the agent install script + releases/CI, app-secret encryption at rest,
TOTP 2FA with recovery codes, email verification, rate limiting,
security headers, agent mTLS certificate issuance, a VPS-panel landing
page, and production deploy prep (`docker-compose.prod.yml`, Caddy,
backup script, runbooks). See [`docs/PHASE5.md`](docs/PHASE5.md) for
evidence and honest gaps (notably: nothing is deployed yet, no real
gateway has moved money, and real Docker/Caddy/SSL/S3 remain unverified
without a VPS — the acceptance gate is in `docs/DEPLOY.md`).

**Built**

- PostgreSQL store (embedded migrations 0001-0010 + idempotent
  plan/catalog seeds), in-memory fallback when `DATABASE_URL` is unset
- Agent WebSocket channel (outbound from the VPS, hashed credential,
  heartbeat, commands, console/stats events, reconnect/backoff)
- Stack lifecycle in the agent via the Docker Engine API (per-app network,
  multi-container stacks, volumes, isolation limits, logs, stdin, stats)
- Caddy reverse proxy managed by the agent (domains, auto-SSL, 80/443
  conflict detection with proxy-less host-port fallback)
- Apps/domains/env/public-port APIs + audit log; panel with My VPS, app
  store catalog + create wizard, app detail with live logs
- File manager (volume-confined), web terminal, backups + restore
  (retention by plan), metrics history + alerts, cron jobs + scheduler
- Billing: subscriptions/invoices/payments, idempotency, webhook replay
  protection, Stripe/bKash/Nagad/manual/mock adapters, grace downgrade
- Admin: KPIs/MRR, user plan override + suspension, plans CRUD, catalog
  toggle, mark-paid/refund-record, announcements, tickets, audit, settings
- Docker Compose stack: Postgres + API + Web with healthchecks
- Team members (audit #11): email invites (hashed, single-use, expiring),
  admin/member/viewer roles over the owner's VPS/apps, plan
  `subuser_limit` enforced at invite + accept; billing stays owner-only
- Host tools (audit #12): per-VPS opt-in host command exec (non-PTY,
  audited, owner/admin), firewall allow-rule management
  (ufw/nftables/iptables, SSH/80/443 lockout protection), and
  authorized_keys management
- Node.js git deploy (audit #13): public https repos cloned + built on
  the VPS (generated Dockerfile when the repo has none), redeploy,
  stored build logs, dependency readiness wait with a `degraded`
  status + reason, per-service status/stats

**Stubbed / intentionally not yet**

- No real merchant credentials yet — gateways refuse checkout until
  configured; refunds via gateway API where supported (Stripe/bKash),
  otherwise labelled manual records; VAT via VAT_RATE (default 0)
- Git deploy is public-repos-only (no token storage yet); host exec is
  non-PTY command exec, not an interactive host terminal
- mTLS is optional: without a panel CA (`AGENT_CA_CERT_PEM`) agents use
  bearer-credential auth only. With a CA, Caddy verifies the agent
  certificate and forwards its identity; the API enforces cert-to-node
  binding only for headers from trusted proxies (see docs/PHASE5.md)
- Nothing is deployed yet and no real VPS has run the agent: Docker/
  Caddy/SSL/app boots/S3/gateways are unverified until the real-VPS
  acceptance test in `docs/DEPLOY.md` passes

## Roadmap

| Phase | Focus |
|-------|-------|
| 0 — Foundation | Repo, schema, API/agent/web skeletons, compose stack |
| **1 — Core panel** (done) | Postgres store, agent WS channel, Docker lifecycle, template, console streaming, create wizard |
| **2 — VPS core** (done) | One-click app catalog (Minecraft seed replaced), reverse proxy + domains + auto SSL, databases, custom images, env editing |
| **3 — Panel depth** (done) | File manager, web terminal, S3 backups/restore, monitoring + Telegram/email alerts, cron (firewall/SSH keys + team members deferred) |
| **4 — Billing + admin** (done) | bKash/Nagad (BDT) + Stripe (USD), subscriptions, invoices, grace/downgrade, admin completion |
| **5 — Hardening** (done) | mTLS issuance, 2FA/email verification, secret encryption, rate limits, landing, prod deploy prep |
| Audit fixes #2-#14 (done, local) | Security/correctness audit fixes incl. team members, host tools, git deploy — see `docs/FIXES.md`; launch still gated on the real-VPS acceptance test + owner actions |

## Security notes

- **The panel never stores a customer's VPS root password** — there is no
  field for it anywhere in the schema, by design. Customers install the agent
  themselves; the panel only ever talks to the agent.
- **Tokens are stored hashed.** Session tokens, node join tokens, agent
  tokens, and API keys are stored as hashes (`*_hash` columns); the raw token
  is shown once and never persisted.
- Join tokens are one-time and short-lived (`JOIN_TOKEN_TTL_MINUTES`).
- Passwords are stored as `password_hash` only (PBKDF2-HMAC-SHA256,
  210k iterations, per-password salt — see `apps/api/internal/auth`).
- Money is stored in minor units (`amount_minor`: cents for USD, paisa for
  BDT) — never floats.
- `.env` is git-ignored. `.env.example` contains placeholders only.
- Change `ADMIN_PASSWORD` and the Postgres password before any deployment,
  and put the panel behind HTTPS.

## Next steps

1. Real-VPS acceptance test (`docs/DEPLOY.md`): agent join -> WordPress +
   n8n boot -> domain HTTPS via Caddy -> database app -> backups -> host
   tools -> git deploy. This is the launch gate.
2. Owner: bKash/Nagad merchant accounts; verify Stripe BD eligibility
   (Paddle/Lemon Squeezy fallback) — steps in `docs/PHASE4.md`.
3. Phase 5: hardening + launch (mTLS issuance, 2FA, deploy).
4. Hosted `install-agent.sh` + supported-OS list.
