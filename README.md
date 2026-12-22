# Omeluvo Zone

**BYOS game-server / container panel** — customers connect their own VPS and
manage game servers and containers from one panel. Omeluvo Zone does **not**
sell hosting: the servers run on hardware the customer already owns or rents.

- Panel: <https://zone.omeluvo.online> (marketing landing exists separately;
  it is not in this repo yet)
- Model: freemium — limits are on nodes / servers / subusers, not on the
  customer's own hardware
- Payments (Phase 3): bKash / Nagad in BDT, Stripe in USD. The schema fields
  for both gateways already exist; no payment code runs in Phase 0.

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
                               │  Phase 1: WSS / mTLS channel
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
  billing records, admin. Phase 0 uses an **in-memory store**; the PostgreSQL
  schema in `db/migrations/` is ready for the Phase 1 swap.
- **apps/agent** — Go daemon the customer installs on their own VPS. It joins
  with a one-time join token, then heartbeats and (Phase 1+) controls Docker
  containers on that machine. The panel never logs into the VPS.
- **apps/web** — Next.js customer + admin panel shell.
- **PostgreSQL 16** — system of record from Phase 1 (schema ships now).
- **Redis 7** — sessions / queues / rate limits / pub-sub from Phase 1+.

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
│       └── 0001_init.sql      # full PostgreSQL schema + plan seeds
└── docs/
    └── PHASE0.md              # what Phase 0 built, what is stubbed, Phase 1 list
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

## Phase 0 scope

Phase 0 is the **foundation**: repo shape, schema, API/agent/web skeletons that
boot and talk to each other. It is not yet usable to run a real game server.

**Built**

- Go API skeleton (health check, auth + panel endpoints) on an in-memory store
- Go agent skeleton (join/heartbeat shape, no Docker control yet)
- Next.js web shell (customer + admin routes, wired to the API URL)
- Full PostgreSQL schema (`db/migrations/0001_init.sql`) incl. plans,
  subscriptions, invoices, payments, nodes, servers, templates, subusers,
  backups, databases, schedules, API keys, audit logs, tickets, announcements
- Docker Compose stack: Postgres + Redis + API + Web with healthchecks

**Stubbed / intentionally not yet**

- In-memory store in the API (data resets on restart) — Postgres store is Phase 1
- No Docker lifecycle control, console streaming, file manager, or backups
- No payments (bKash/Nagad/Stripe are Phase 3; schema only for now)
- No email verification or 2FA enforcement (fields exist in the schema)
- `install-agent.sh` is not served yet — agent install is manual in Phase 0

See [`docs/PHASE0.md`](docs/PHASE0.md) for the full list and the Phase 1
checklist.

## Roadmap

| Phase | Focus |
|-------|-------|
| **0 — Foundation** (this) | Repo, schema, API/agent/web skeletons, compose stack |
| 1 — Core panel | Postgres store, agent WSS/mTLS channel, Docker lifecycle, Minecraft template, console streaming, server-create wizard, hosted install script |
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

1. Phase 1: implement the Postgres-backed store behind the existing API
   interfaces and drop the in-memory store.
2. Agent ↔ panel WSS/mTLS channel with heartbeat + Docker lifecycle.
3. First template (Minecraft) end to end: create → install → console → stop.
4. Host `install-agent.sh` so node join is one copy-pasted command.
5. Verify the compose stack and web shell on a real browser at 390px width.
