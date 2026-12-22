# Omeluvo Zone — Phase 0

> **Pivot note (2026-12-22):** product direction is now a BYOS **VPS
> management panel + one-click app store**, not a game-server panel — see
> [`ROADMAP.md`](ROADMAP.md). This file is the Phase 0 historical record;
> "game server" wording below reflects the original assumption.

Phase 0 is the **foundation** for the BYOS freemium panel at
`zone.omeluvo.online`: customers will connect their own VPS via a Go agent and
manage game servers/containers. Phase 0 proves the repo shape, the schema, and
that API + agent + web boot and talk to each other. It does **not** run a real
game server yet.

Stack: Go API (`apps/api`, :8080) · Go agent (`apps/agent`) · Next.js web
(`apps/web`, :3000) · PostgreSQL 16 · Redis 7.

Plans (draft prices, unapproved): Free $0 — 1 node / 3 servers / 2 subusers ·
Pro $4.99/mo (599 BDT) — 3 / 15 / 10 · Team $12.99/mo (1499 BDT) — 10 / 50 / 50.
Payments are Phase 3 (bKash/Nagad BDT + Stripe USD); only schema fields exist now.

## What was built

### Root project files

| File | Purpose |
|------|---------|
| `README.md` | Overview, architecture, quickstart, roadmap, security notes |
| `.env.example` | All env vars with placeholder/dev defaults (no real secrets) |
| `Makefile` | `help`, `api`, `agent`, `web`, `build`, `test`, `fmt`, `compose-up`, `compose-down`, `db-migrate`, `clean` |
| `docker-compose.yml` | postgres + redis + api + web, healthchecks, named volumes |
| `.gitignore` | Node/Next, Go binaries, `.env`, agent state, OS files |

### Database schema — `db/migrations/0001_init.sql`

Full PostgreSQL 16 schema, re-runnable (`CREATE TABLE IF NOT EXISTS`,
`ON CONFLICT DO NOTHING` seeds), `pgcrypto` for `gen_random_uuid()`, `citext`
for case-insensitive email. Money in minor units (cents/paisa), tokens stored
hashed, and **no column anywhere for a customer's VPS root password**.

Tables: `plans` (seeded Free/Pro/Team) · `users` · `sessions` ·
`subscriptions` · `invoices` · `payments` · `nodes` · `node_join_tokens` ·
`templates` · `template_variables` · `servers` · `server_allocations` ·
`subusers` · `backups` · `databases` · `schedules` · `api_keys` ·
`audit_logs` · `tickets` · `ticket_replies` · `announcements` · `settings`.
Indexes on foreign keys, token hashes (unique), status fields, and
`audit_logs.created_at`.

Compose mounts `db/migrations/` into Postgres'
`/docker-entrypoint-initdb.d`, so the schema is applied on first DB init.

### API — `apps/api` (Go, :8080)

Skeleton panel API on an **in-memory store** (data resets on restart).
Actual Phase 0 endpoint surface (verified against `apps/api/internal/httpapi/server.go`, 2026-12-22):

```
GET    /healthz                        health check (compose healthcheck)
POST   /api/v1/auth/register           create account
POST   /api/v1/auth/login              log in (session token)
POST   /api/v1/auth/logout             log out
GET    /api/v1/me                      current user + plan
GET    /api/v1/plans                   list plans / limits
GET    /api/v1/nodes                   list my nodes
POST   /api/v1/nodes/join-token        create one-time node join token (plan limit enforced)
POST   /api/v1/agent/register          agent registers with join token
POST   /api/v1/agent/heartbeat         agent heartbeat / capacity report
GET    /api/v1/servers                 list my servers (empty in Phase 0)
GET    /api/v1/admin/overview          admin: overview KPIs
GET    /api/v1/admin/users             admin: list users
```

Not in Phase 0 (Phase 1+): templates API, server create/detail/delete,
admin nodes API.

### Agent — `apps/agent` (Go)

Skeleton daemon for the customer's VPS: configuration, join-token exchange and
heartbeat shape. **No Docker control yet** — it does not create, start, or stop
containers in Phase 0.

### Web — `apps/web` (Next.js, :3000)

Panel shell wired to `NEXT_PUBLIC_API_URL`. Actual Phase 0 routes
(verified against `apps/web/app/`, 2026-12-22):

```
/                     landing / redirect to login or dashboard
/login                log in
/register             create account
/dashboard            customer overview (plan usage, nodes, servers)
/dashboard/nodes      my nodes + "connect a VPS" (join token, install command)
/dashboard/servers    my servers (empty state in Phase 0)
/dashboard/billing    plan table (USD/BDT drafts) + Phase 3 payment note
/dashboard/settings   account settings
/admin                admin overview
/admin/users          admin: users
/admin/nodes          admin: nodes (placeholder)
/admin/templates      admin: templates (placeholder)
/admin/plans          admin: plans (placeholder)
/admin/audit          admin: audit log (placeholder)
```

Not in Phase 0 (Phase 1+): server-create wizard and server detail pages.

The marketing landing page exists separately and is **not** in this repo yet.

## How to run

### Docker Compose

```bash
cp .env.example .env     # optional — compose has dev defaults for everything
docker compose up --build
# or: make compose-up
```

- Web: <http://localhost:3000> · API: <http://localhost:8080/healthz>
- Postgres `localhost:5432`, Redis `localhost:6379`
- Stop: `docker compose down` (`-v` also wipes the database volume)

### Local development

Prerequisites: Go 1.22+, Node.js 20+.

```bash
make api      # Go API on :8080
make web      # Next.js panel on :3000
make agent    # agent skeleton
make test     # go test ./... in apps/api and apps/agent
make help     # all targets
```

Postgres/Redis only, while running apps locally:

```bash
docker compose up -d postgres redis
make db-migrate   # apply db/migrations/*.sql via psql to $DATABASE_URL
```

## Intentionally stubbed

These are deliberate Phase 0 cuts, not bugs:

- **In-memory store** in the API — all data resets on restart. The Postgres
  schema ships now so Phase 1 is a store swap, not a redesign.
- **No Docker control** — the agent cannot create/start/stop containers.
- **No payments** — bKash/Nagad/Stripe are Phase 3; only schema fields exist.
  Plan limits may be displayed but are not billing-enforced.
- **No email verification / 2FA enforcement** — `email_verified_at` and
  `totp_secret` columns exist; the flows do not.
- **No console, file manager, backups, databases, or schedules** in the UI/API,
  though their tables exist.
- **`install-agent.sh` is not served yet** — there is no hosted one-command
  install; the agent is built/run manually in Phase 0.
- **No real-time channel** — agent communication is join + heartbeat shape
  only; the WSS/mTLS channel is Phase 1.

## Phase 1 checklist

- [ ] Postgres-backed store implementing the existing API store interfaces;
      remove the in-memory store; run `0001_init.sql` via `make db-migrate`
- [ ] Agent ↔ panel **WSS channel with mTLS** (or signed agent tokens over
      WSS): heartbeat, capacity report, command dispatch, reconnect/backoff
- [ ] **Docker lifecycle** in the agent: create / start / stop / restart /
      delete containers, port allocations, volume mounts, resource limits
- [ ] **Minecraft template** seeded end to end (image, startup, variables,
      default port 25565) as the first real server type
- [ ] **Console streaming**: live container logs + command input over the
      agent channel to the web UI
- [ ] **Server-create wizard** in the web panel: template → node → resources
      → variables → create, with plan-limit checks (nodes/servers/subusers)
- [ ] **Install-script hosting**: `install-agent.sh` served by the panel so
      node join is one copy-pasted command with the join token embedded
- [ ] Node status transitions (pending → online → offline) from heartbeats,
      surfaced in customer + admin node lists
- [ ] Session persistence in Postgres/Redis; hashed tokens end to end

## Verification notes

Verified 2026-12-22 (Go 1.23.4 installed locally, Node 24):

- [x] `gofmt` clean; `go vet ./...`, `go test ./...`, `go build` pass in
      `apps/api` (auth/store/httpapi tests) and `apps/agent`
- [x] API smoke test with curl: health, plans, register, login (wrong
      password 401), `/me`, join-token, **agent binary** register +
      heartbeat (node online with real hostname/capacity), join-token reuse
      401, Free-plan 2nd node 403 `plan_limit_exceeded`, servers empty list,
      customer on admin endpoint 403, seeded admin overview/users OK,
      logout then `/me` 401
- [x] Web: `npm install` + `npm run build` pass (Next.js 15.5, 18 routes,
      types checked); production server serves `/login` and `/dashboard`
      with HTTP 200
- [x] No `.env` in repo; no real secrets (only test-fixture passwords)
- [ ] `docker compose up --build` — NOT verified (Docker not installed in
      the build VM); compose YAML parses, Dockerfiles are standard
- [ ] Schema applied on fresh Postgres volume — NOT verified (no Docker);
      SQL is plain PostgreSQL 16, review before first real run
- [ ] Register → login → dashboard in a real browser (visual/mobile check)

Results / date / verifier: 2026-12-22, Muse (automated build + smoke tests)
