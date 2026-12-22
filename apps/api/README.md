# Omeluvo Zone API (Phase 0)

Go 1.23, **standard library only** — `go.mod` has no dependencies, so it
builds offline. Phase 0 uses an in-memory store (data resets on restart);
PostgreSQL lands in Phase 1 behind the same `store.Store` interface.

BYOS freemium model: customers connect their own VPS via the agent
(`../agent`) using a single-use join token. Plans: Free (1 node / 3 servers
/ 2 subusers, $0), Pro (3 / 15 / 10, $4.99, ৳599 draft), Team (10 / 50 / 50,
$12.99, ৳1,499 draft).

## Run

```bash
cd apps/api
go run ./cmd/api

# with a seeded admin + production-ish origins:
PORT=8080 \
WEB_ORIGIN=http://localhost:3000 \
PANEL_PUBLIC_URL=http://localhost:8080 \
ADMIN_EMAIL=you@example.com \
ADMIN_PASSWORD='change-me-please' \
go run ./cmd/api
```

Docker:

```bash
docker build -t omeluvo-zone-api .
docker run --rm -p 8080:8080 \
  -e ADMIN_EMAIL=you@example.com -e ADMIN_PASSWORD='change-me-please' \
  omeluvo-zone-api
```

Tests: `go test ./...` · Vet: `go vet ./...`

## Environment

| Variable | Default | Purpose |
|---|---|---|
| `PORT` | `8080` | Listen port |
| `WEB_ORIGIN` | `http://localhost:3000` | CORS origin (credentials allowed) |
| `ADMIN_EMAIL` | — | Seed admin (needs `ADMIN_PASSWORD` too) |
| `ADMIN_PASSWORD` | — | Seed admin password; existing admin is never overwritten |
| `SESSION_TTL_HOURS` | `168` | Login session lifetime |
| `JOIN_TOKEN_TTL_MINUTES` | `30` | Node join-token lifetime |
| `PANEL_PUBLIC_URL` | `http://localhost:8080` | Base URL used in the agent install command |

## Auth

User endpoints accept `Authorization: Bearer <token>` **or** the
`oz_session` cookie (HttpOnly, SameSite=Lax, set on register/login).
Agent endpoints accept `Authorization: Bearer <agent_token>`.
Passwords are PBKDF2-HMAC-SHA256 (~210k iterations, salted); session, join,
and agent tokens are stored only as SHA-256 hashes.

All errors: `{"error":{"code":"...","message":"..."}}`.

## Endpoints

| Method & path | Auth | Description |
|---|---|---|
| `GET /healthz` | — | `{"status":"ok","service":"omeluvo-zone-api","version":"0.1.0"}` |
| `POST /api/v1/auth/register` | — | `{email,password,name}` → 201 `{token,user}` + cookie. 409 `email_taken`, 400 `validation_error` (password ≥ 8). New users: `customer` / `free`. |
| `POST /api/v1/auth/login` | — | `{email,password}` → 200 `{token,user}` + cookie. 401 `invalid_credentials`. |
| `POST /api/v1/auth/logout` | session | Revokes session, clears cookie → `{"ok":true}` |
| `GET /api/v1/me` | user | `{user, plan:{slug,name,node_limit,server_limit,subuser_limit}, usage:{nodes,servers,node_limit,server_limit}}` |
| `GET /api/v1/plans` | — | `{plans:[{slug,name,node_limit,server_limit,subuser_limit,price_usd_cents,price_bdt_paisa}]}` |
| `GET /api/v1/nodes` | user | Own nodes: `{nodes:[{id,name,status,hostname,os,arch,agent_version,capacity,last_heartbeat_at,created_at}]}` |
| `POST /api/v1/nodes/join-token` | user | `{name}` → 201 `{join_token,node_name,expires_at,install_command}`. 403 `plan_limit_exceeded` at plan node limit. Token is hashed, expiring, single-use, account-bound. |
| `POST /api/v1/agent/register` | join token | `{join_token,hostname,os,arch,agent_version,capacity:{cpu_cores,memory_mb,disk_mb}}` → 201 `{node_id,agent_token,heartbeat_interval_seconds:15}`. 401 `invalid_join_token`. Agent token shown once. |
| `POST /api/v1/agent/heartbeat` | agent | `{agent_version,capacity}` → `{ok:true,server_time}`; marks node online. |
| `GET /api/v1/servers` | user | `{servers:[]}` (Phase 0 placeholder) |
| `GET /api/v1/admin/overview` | admin | `{users,nodes_total,nodes_online,servers,plans}`; 403 `forbidden` otherwise |
| `GET /api/v1/admin/users` | admin | `{users:[{id,email,name,role,plan_slug,created_at}]}` |

The install command returned by join-token looks like:

```bash
curl -sSL <PANEL_PUBLIC_URL>/install-agent.sh | sudo bash -s -- --panel <PANEL_PUBLIC_URL> --token <join_token>
```

## Layout

```
cmd/api/main.go          entrypoint, admin seed, graceful shutdown
internal/config/         env configuration
internal/store/          Store interface + in-memory implementation, seeded plans, audit log
internal/auth/           PBKDF2-HMAC-SHA256, token generation/hashing, IDs
internal/httpapi/        routes, handlers, CORS + logging middleware
```

Audit entries (register, login, join-token created, agent register, admin
seeded) are kept in the store; no endpoint exposes them yet.

## Phase 1 TODO

- PostgreSQL store implementation + migrations
- Game server CRUD + Docker orchestration via agent commands
- Payments (bKash/Nagad + Stripe), plan upgrades, subusers
- Node offline detection from stale heartbeats
- `install-agent.sh` served by the panel
