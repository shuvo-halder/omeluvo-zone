# Omeluvo Zone

**BYOS game-server / container panel** — customers connect their own VPS and
manage game servers and containers from one panel. Omeluvo Zone does **not**
sell hosting: the servers run on hardware the customer already owns or rents.

- Panel: <https://zone.omeluvo.online> (marketing landing exists separately;
  it is not in this repo yet)
- Model: freemium — limits are on nodes / servers / subusers, not on the
  customer's own hardware
- Payments (Phase 3): bKash / Nagad in BDT, Stripe in USD. The schema fields
  for both gateways already exist; no payment code runs yet.

| Plan | Price (draft) | Nodes | Servers | Subusers |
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
                        │      │                    └─► Redis 7   │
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
        Docker containers  (game servers, apps)
        ports / allocations, volumes, console, files, backups
```

- **apps/api** — Go panel API. Auth, plans/limits, nodes, servers, templates,
  billing records, admin. PostgreSQL store when `DATABASE_URL` is set
  (migrations + seeds run at boot); in-memory fallback for dev/tests.
- **apps/agent** — Go daemon the customer installs on their own VPS. It joins
  with a one-time join token, holds an outbound WebSocket to the panel
  (heartbeat, commands, console/stats events) and controls Docker
  containers on that machine. The panel never logs into the VPS.
- **apps/web** — Next.js customer + admin panel (create-server wizard,
  live console, power controls).
- **PostgreSQL 16** — system of record (schema in `db/migrations/`).
- **Redis 7** — in compose; sessions/queues/rate limits land in later phases.

## Repo layout

```
omeluvo-zone/
├── README.md                  # this file
├── .env.example               # copy to .env, fill in locally (never commit .env)
├── Makefile                   # dev shortcuts: make help
├── docker-compose.yml         # postgres + redis + api + web
├── apps/
│   ├── api/                   # Go panel API        (:8080)
│   ├── agent/                 # Go node agent       (runs on customer VPS)
│   └── web/                   # Next.js panel       (:3000)
├── db/
│   └── migrations/
│       ├── 0001_init.sql      # full PostgreSQL schema + plan seeds
│       └── 0002_phase1.sql    # sessions.revoked_at, server env, Minecraft seed
└── docs/
    ├── PHASE0.md              # Phase 0 foundation notes
    └── PHASE1.md              # Phase 1 vertical slice: what works, evidence, gaps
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
- Redis: `localhost:6379`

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

Postgres/Redis only, if you want them while running apps locally:

```bash
docker compose up -d postgres redis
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
| `REDIS_URL` | `redis://localhost:6379/0` | Redis DSN (Phase 1+) |
| `NEXT_PUBLIC_API_URL` | `http://localhost:8080` | API URL the browser calls (baked into web build) |
| `POSTGRES_USER` / `POSTGRES_PASSWORD` / `POSTGRES_DB` | `omeluvo` / `omeluvo` / `omeluvo` | Compose Postgres credentials |

## Status — Phase 1 (vertical slice)

Register → connect your own VPS with the agent → create a Minecraft server
from the panel → live console, commands, power controls, stats, delete —
with freemium plan limits enforced. See [`docs/PHASE1.md`](docs/PHASE1.md)
for details, verification evidence and honest gaps (notably: real-Docker
boot not yet verified on a VPS, mTLS cert issuance is Phase 4).

**Built**

- PostgreSQL store (embedded migrations + idempotent plan/template seeds),
  in-memory fallback when `DATABASE_URL` is unset
- Agent WebSocket channel (outbound from the VPS, hashed credential,
  heartbeat, commands, console/stats events, reconnect/backoff)
- Docker lifecycle in the agent via the Engine API over the unix socket
  (create/start/stop/restart/kill/remove, logs, stdin, stats, isolation
  limits) with the Minecraft (Java) template seeded
- Server APIs + audit log; web create-server wizard, server list with live
  status, server detail page with live console
- Docker Compose stack: Postgres + Redis + API + Web with healthchecks

**Stubbed / intentionally not yet**

- No file manager, backups, subusers, databases, schedules (Phase 2)
- No payments (bKash/Nagad/Stripe are Phase 3; schema only for now)
- No email verification or 2FA enforcement (Phase 4)
- mTLS certificate issuance/rotation (Phase 4); optional mTLS config exists
- `install-agent.sh` is not served yet — agent install is manual for now

## Roadmap

| Phase | Focus |
|-------|-------|
| 0 — Foundation | Repo, schema, API/agent/web skeletons, compose stack |
| **1 — Core panel** (this) | Postgres store, agent WS channel, Docker lifecycle, Minecraft template, console streaming, server-create wizard |
| 2 — Panel depth | File manager, backups, subusers/permissions, databases, schedules, API keys, tickets, announcements |
| 3 — Billing | bKash/Nagad (BDT) + Stripe (USD), subscriptions, invoices, plan-limit enforcement, dunning |
| 4 — Hardening & launch | Email verification, 2FA, rate limits, audit review, backups/DR, deploy to `zone.omeluvo.online` |

## Security notes

- **The panel never stores a customer's VPS root password** — there is no
  field for it anywhere in the schema, by design. Customers install the agent
  themselves; the panel only ever talks to the agent.
- **Tokens are stored hashed.** Session tokens, node join tokens, agent
  tokens, and API keys are stored as hashes (`*_hash` columns); the raw token
  is shown once and never persisted.
- Join tokens are one-time and short-lived (`JOIN_TOKEN_TTL_MINUTES`).
- Passwords are stored as `password_hash` only (bcrypt/argon2 in the API).
- Money is stored in minor units (`amount_minor`: cents for USD, paisa for
  BDT) — never floats.
- `.env` is git-ignored. `.env.example` contains placeholders only.
- Change `ADMIN_PASSWORD` and the Postgres password before any deployment,
  and put the panel behind HTTPS.

## Next steps

1. Verify on a real VPS with Docker: agent join → Minecraft boot → console.
2. Host `install-agent.sh` so node join is one copy-pasted command.
3. Phase 2: file manager, backups, subusers, databases, schedules.
4. Verify the compose stack and web shell on a real browser at 390px width.
