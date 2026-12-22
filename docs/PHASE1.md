# Omeluvo Zone — Phase 1

> **Pivot note (2026-12-22):** the product is a BYOS **VPS management
> panel + one-click app store**, not a game-server panel — see
> [`ROADMAP.md`](ROADMAP.md). The Minecraft template below was the Phase 1
> proof container and is superseded/replaced by the app catalog in
> Phase 2. Everything else in this document — PostgreSQL store, agent
> WebSocket channel, Docker lifecycle, limits, console — is reused
> unchanged as the VPS panel engine. This file stays as the Phase 1
> historical record.

Phase 1 is the **vertical slice**: a customer can register, connect their
own VPS with the agent, create a Minecraft server on it from the panel,
watch the live console, send commands, start/stop/restart/kill, see basic
stats, and delete the server — with plan limits enforced.

Branch: `phase-1-postgres-agent-docker` (step commits, then merge to `main`).

## What works

### PostgreSQL store
- `apps/api/internal/store/postgres.go` implements the full `Store`
  interface on PostgreSQL via `database/sql` + pgx (`github.com/jackc/pgx/v5`).
- Selected by `DATABASE_URL`; unset = in-memory store (dev/tests, resets on
  restart).
- Embedded migration runner: `db/migrations/0001_init.sql` +
  `0002_phase1.sql` (byte-identical embedded copies, guarded by a test),
  tracked in `schema_migrations`, applied idempotently at boot.
- Plans (Free/Pro/Team) and the Minecraft template + variables are seeded
  with upserts on every boot.
- `0002` adds `sessions.revoked_at`, `servers.env` (resolved template env),
  `servers.allocation_port/protocol`, and the Minecraft template seed.

### Agent channel (WebSocket)
- Agent dials **out** to `GET /api/v1/agent/ws` (`wss://` in production),
  authenticated with its agent credential as a Bearer token (only the
  SHA-256 hash is stored). No inbound panel port on the customer VPS.
- Heartbeat + capacity over the socket every 15s; node goes `offline` when
  the socket drops. Reconnect with exponential backoff + jitter (1s→60s);
  a 401 (dead credential) is fatal and tells the user to re-join.
- Commands API → agent: `create`, `start`, `stop`, `restart`, `kill`,
  `remove`, `console_attach`, `console_input`, `stats`.
- Events agent → API: `status`, `console` (log lines), `stats`,
  `command_result`. The API only accepts events for servers owned by that
  node, updates server status/container ID, and broadcasts to subscribed
  browser consoles.
- **mTLS (partial, honest):** optional support is implemented — API serves
  TLS with `API_TLS_CERT`/`API_TLS_KEY` and verifies client certificates
  when presented (`API_CLIENT_CA`, `VerifyClientCertIfGiven`); the agent
  accepts `--tls-ca` / `--tls-cert` / `--tls-key` (or `PANEL_TLS_*` env).
  Certificate **issuance/rotation** at join time is not built; that is
  Phase 4 hardening. Until then the channel relies on WSS + the hashed
  agent credential.

### Agent Docker lifecycle
- Docker Engine API over the unix socket (`--docker-socket` /
  `DOCKER_SOCKET`, default `/var/run/docker.sock`) — never shells out to
  the `docker` CLI.
- Create from template image (Minecraft: `itzg/minecraft-server:latest`,
  `EULA=TRUE`, `TYPE=PAPER`, `VERSION=LATEST`, `MEMORY` derived from the
  server limit with JVM headroom), pull-if-missing, deterministic container
  name `oz-<serverid>` and data volume `oz-<serverid>-data` mounted at
  `/data`, host port binding from the allocation, memory/CPU limits
  (`Memory`, `NanoCpus`), pids limit 512, `CapDrop: ALL` + only
  `CHOWN/DAC_OVERRIDE/SETUID/SETGID` (the itzg entrypoint chowns `/data`
  then drops to its unprivileged user — the image starts as root by
  design, so `User` is not forced), `no-new-privileges`, log rotation
  (10m × 3), `unless-stopped` restart policy.
- Start/stop (30s grace)/restart/kill/remove (+ volume delete on server
  delete), inspect, log streaming with Docker frame demultiplexing,
  console stdin via the attach endpoint, one-shot stats
  (CPU %, memory MB/%, network RX/TX).

### API endpoints (new)
```
GET    /api/v1/templates                 template catalogue + variables
POST   /api/v1/servers                   create (plan limit, node ownership,
                                         node online + agent connected,
                                         port auto-allocation)
GET    /api/v1/servers                   my servers
GET    /api/v1/servers/{id}              one server (owner only)
POST   /api/v1/servers/{id}/power        start|stop|restart|kill (202)
DELETE /api/v1/servers/{id}              delete record + agent remove
GET    /api/v1/servers/{id}/stats        last stats; nudges agent for fresh
GET    /api/v1/servers/{id}/console      browser console WebSocket
GET    /api/v1/agent/ws                  agent channel WebSocket
```
Audit entries: `server.create`, `server.power.<action>`, `server.delete`
(plus Phase 0 auth/node entries). `/me` usage now reports real server count.

### Web panel
- `/dashboard/servers`: live-status list (10s refresh) + create-server
  wizard (name, online node, template, memory; port auto-assigned;
  disabled at plan limit / with no online node).
- `/dashboard/servers/[id]`: status, power buttons, delete, basic stats
  (5s poll), live console over WebSocket with reconnect, command input.

## How to run

```bash
# Full stack (Postgres + Redis + API + web)
docker compose up --build

# Or locally: Postgres anywhere, then
DATABASE_URL='postgres://omeluvo:omeluvo@localhost:5432/omeluvo?sslmode=disable' \
  make api
make web

# On the customer VPS (Docker installed): build/run the agent with the
# join token from the panel's My Nodes page
cd apps/agent && go build -o omeluvo-agent ./cmd/agent
./omeluvo-agent --panel https://zone.omeluvo.online --token <join-token>
```

Key env vars: `DATABASE_URL` (unset = in-memory), `PORT`, `WEB_ORIGIN`,
`PANEL_PUBLIC_URL`, `ADMIN_EMAIL`/`ADMIN_PASSWORD`, optional
`API_TLS_CERT`/`API_TLS_KEY`/`API_CLIENT_CA`. Agent: `PANEL_URL`,
`JOIN_TOKEN`, `DOCKER_SOCKET`, `PANEL_TLS_CA/CERT/KEY`. See `.env.example`.

## Honest stubs / gaps
- **Real Docker daemon not verified in the build VM** (no Docker there).
  The Engine client is verified against a fake daemon on a unix socket
  (unit test + live E2E with the real agent binary). First run on a real
  VPS must confirm image pull, Minecraft boot, console stdin and stats.
- mTLS cert issuance/rotation deferred to Phase 4 (see above).
- No file manager, backups, subusers, databases, schedules (Phase 2);
  no payments (Phase 3); no email verification/2FA (Phase 4).
- `install-agent.sh` still not served — agent install is manual
  (build/copy binary, run with join token). Phase 5/launch item.
- Stats are last-known snapshots in API memory (not persisted); console
  history is the container's last 100 log lines on attach.
- Redis is in compose but unused by the API yet.
- Draft plan prices unchanged (Pro $4.99/৳599, Team $12.99/৳1499).

## Acceptance checklist & evidence (2026-12-22)
- [x] Postgres store behind `Store`; `DATABASE_URL` selection; in-memory
      fallback. Migrations + seeds idempotent.
      Evidence: user-space PostgreSQL 16.16 in the VM; `TestPostgresStoreLive`
      applied 0001+0002; API smoke register→login→join-token→agent
      register→templates→nodes, then **API restart → login + node still
      present** (persistence proven).
- [x] Agent WSS-ready channel: credential auth (hashed at rest), heartbeat,
      commands, events, reconnect/backoff. mTLS optional config; issuance
      deferred (documented above).
- [x] Docker lifecycle via Engine API over unix socket with isolation
      limits. Evidence: `apps/agent/internal/docker` fake-daemon test
      (create payload caps/limits/port/volume/`MEMORY=1536M`, logs demux,
      stdin attach, stats parse, lifecycle calls).
- [x] API: templates, create with limit/ownership/online checks + port
      allocation (25565→25566→25567), list/get/power/delete/stats/console
      WS, audit entries. Evidence: `TestServerLifecycleWithFakeAgent`
      (fake agent on the real WS channel; 4th server on Free → 403
      `plan_limit_exceeded`; foreign user → 404) and live E2E below.
- [x] Web wizard + list + detail/console/power/stats.
      Evidence: `npm run build` passes (19 routes incl.
      `/dashboard/servers/[id]`). No real-browser visual check yet.
- [x] Live E2E (real API on Postgres + real agent binary + fake Docker
      daemon): register → join → node online → create Minecraft server
      (port 25565, installing→online, container id recorded) → stop →
      offline → start → stats (CPU 40%, 1000 MB) → 2 extra servers →
      4th rejected 403 → delete (agent notified, volume delete issued) →
      usage 2/3.
- [x] `gofmt`, `go vet`, `go test ./...`, `go build` pass for API + agent.
- [ ] Real Docker + real Minecraft boot on a VPS — **not verified** (no
      Docker in build VM).
- [ ] `docker compose up --build` — **not verified** (same reason);
      compose already passes `DATABASE_URL` to the API.
