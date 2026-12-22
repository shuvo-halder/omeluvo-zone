# Omeluvo Zone — Phase 2 (VPS core)

Phase 2 turns the Phase 1 vertical slice into a VPS management panel:
one-click app catalog (multi-container stacks), domains with a Caddy
reverse proxy + automatic HTTPS on the customer's VPS, databases as
apps, custom Docker images, env editing, and a re-labelled panel UI
(My VPS / Apps). The Minecraft template is deactivated; historical rows
still resolve.

## What works

### App catalog (migration `0003_phase2.sql`, embedded copy in the API)

Templates are stack definitions stored as JSON (`templates.stack`):
services with image, env, command, volumes, container port, main flag and
dependencies. Env placeholders `${SECRET:key}`, `${ENV:key}`, `${DOMAIN}`,
`${APP_NAME}` are resolved by the API when the spec is sent to the agent.

| App | Stack | Notes |
|---|---|---|
| WordPress | `wordpress:latest` + `mysql:8` | generated DB passwords |
| n8n | `n8nio/n8n:latest` | `N8N_HOST`/`WEBHOOK_URL` from domain, tz default `Asia/Dhaka`, generated encryption key |
| Nextcloud | `nextcloud:latest` + `postgres:16` | generated DB + admin passwords (admin shown once) |
| Ghost | `ghost:latest` | `url` from domain, SQLite |
| Uptime Kuma | `louislam/uptime-kuma:latest` | |
| Static site | `nginx:alpine` | site-files volume |
| Node.js app | `node:20-alpine` | placeholder server on `PORT` (git deploy later) |
| MySQL / PostgreSQL / Redis | `mysql:8` / `postgres:16` / `redis:7` | private by default, generated credentials, connection string shown once |

Generated secrets are created server-side per app, stored on the server
row (`servers.secrets`, needed to recreate containers exactly), returned
once at create where relevant (database connection string, Nextcloud
admin password), never returned by list/get APIs and never logged.

### Agent stack lifecycle

Per app: Docker network `oz-<id>-net`, containers `oz-<id>-<service>`
(DNS alias = service name), named volumes `oz-<id>-<volume>`, main service
also attached to the shared `oz-proxy` network as `oz-<id>-main`.
Dependencies start first, stop last. Resource limits apply to the main
service (dependencies get half memory, min 256MB). Status aggregates the
stack (main running = online; main stopped with a dependency running =
error). Logs/stats/stdin target the main service. Recreate (env/domain/
port changes) replaces containers but keeps volumes. Delete removes
containers, volumes and the app network.

### Domains + Caddy reverse proxy + auto-SSL

The agent runs one Caddy container (`oz-proxy`, `caddy:2`) publishing
80/443, with certs/config in `oz-proxy-data`/`oz-proxy-config` volumes.
Routes are pushed as a full Caddy JSON config via the admin API, published
on `127.0.0.1:2019` only. Caddy obtains/renews Let's Encrypt certificates
automatically once the domain's A record points at the VPS (the panel
shows DNS guidance with the VPS public IP as seen by the panel).

Conflict rule: if 80/443 are already bound (customer's own Nginx/Apache)
and our proxy is not running, the agent refuses with a clear error and
reports the domain as `error`; apps keep working via their host port
(proxy-less fallback). Domain attach/detach and agent reconnect re-sync
the full route set. Attaching a domain recreates the app so
domain-dependent env (`N8N_HOST`, `WEBHOOK_URL`, Ghost `url`, Nextcloud
trusted domains) picks it up.

### API

- `GET /api/v1/templates` — active catalog (10 apps)
- `POST /api/v1/apps` — catalog or `custom_image` + `container_port`,
  optional `domain`, `public_port`, `env`, `memory_mb`;
  returns `credentials_once`/`dns` where relevant
- `GET/DELETE /api/v1/apps/{id}`, `POST .../power`, `GET .../stats`,
  `GET .../console` (WS logs/input)
- `POST/DELETE /api/v1/apps/{id}/domains[/{hostname}]` — validated,
  unique per VPS, audit-logged
- `PUT /api/v1/apps/{id}/env` — validated (generated keys rejected),
  recreates containers to apply
- `POST /api/v1/apps/{id}/public-port` — expose/hide the main port
  (databases private by default)
- `/api/v1/servers/*` and `/api/v1/nodes` remain as compat aliases;
  `/api/v1/vps` added. Plan app limit still enforced (Free = 3).

### Panel UI

My VPS (was My Nodes), Apps list + app-store catalog grid with
category filter, create wizard (catalog/custom, VPS, domain, public-port
toggle, env defaults), app detail (status, power, live logs, stats,
domains + DNS guidance, env editor, public-port toggle, credentials
shown once after create). Old `/dashboard/nodes` and
`/dashboard/servers` routes redirect to the new ones.

## Verification evidence

- `go vet` + `go test ./...` pass in `apps/api` and `apps/agent`
  (catalog seed/stack tests, fake-agent API test: WordPress 2-service
  spec with consistent generated secret, n8n domain env + `proxy_sync`
  route, domain active/conflict, PostgreSQL private + connection string,
  public-port allocation, env update/recreate, custom image, plan limit
  403, audit entries; fake-Docker agent tests: stack containers/networks/
  volumes/aliases, private DB port, Caddy container 80/443 +
  `127.0.0.1:2019`, admin `/load` config contains domain+upstream,
  80-conflict refusal).
- Real PostgreSQL 16 (user-space): migrations 0001+0002+0003 apply,
  catalog seeded (10 active), WordPress stack + generated-secret flags
  round-trip, Minecraft inactive, idempotent second open.
- Live E2E: real API (Postgres) + real agent binary + fake Docker daemon
  + fake Caddy admin API — register → join VPS → WordPress stack online
  (db+wordpress+oz-proxy containers) → n8n domain route loaded into
  Caddy and marked active → PostgreSQL private with connection string →
  4th app on Free plan 403. `E2E_OK`.
- Web: `npm run build` passes (see commit; routes `/dashboard/vps`,
  `/dashboard/apps`, `/dashboard/apps/[id]`).

## Honest gaps / not yet verified

- **Real Docker daemon, real Caddy, real Let's Encrypt issuance and real
  app boots (WordPress/n8n/…) are NOT verified** — no Docker in the build
  VM. First VPS run must confirm: image pulls, volume ownership
  (n8n/Nextcloud/Ghost non-root users), Caddy admin load, HTTPS issuance,
  80/443 conflict behaviour against a real Nginx.
- No healthchecks: dependencies start before dependents but readiness is
  not awaited (WordPress/Nextcloud retry DB connections themselves).
- `install-agent.sh` still not served; agent install is manual.
- Secrets at rest are plaintext JSON in Postgres (needed for recreate);
  encryption-at-rest / KMS is Phase 5 hardening. DB access must be
  treated as secret-equivalent.
- Node.js app is a placeholder server until git deploy (later phase).
- Stats are main-service only; no per-service breakdown yet.
