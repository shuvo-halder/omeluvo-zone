# Omeluvo Zone — Product Roadmap

Owner decision, 2026-12-22: Omeluvo Zone is **not a game-server panel**.
It is a **BYOS VPS management panel with a one-click app store** —
Coolify/Dokploy-style VPS management, but as a multi-tenant SaaS the
customer just logs into. The Minecraft template shipped in Phase 1 was an
assumption and is replaced in Phase 2; the engine underneath it is reused.

## Product definition

- **BYOS (bring your own server):** the customer rents a VPS anywhere
  (Hetzner, Contabo, DigitalOcean, a local BD provider, …), runs one
  install command, and manages that VPS from Omeluvo Zone. We never sell
  hosting and never hold the customer's root password.
- **One-click apps:** WordPress, n8n, Nextcloud and friends install as
  Docker containers on the customer's VPS, with a domain and automatic
  HTTPS, in a couple of clicks — no SSH, no manual Docker.
- **Freemium SaaS:** free plan for 1 VPS; paid plans raise VPS/app limits.
  bKash/Nagad (BDT) for Bangladesh, Stripe (USD) globally.
- **Bangladesh-first selling points** (what Coolify/Dokploy don't offer):
  Bangla support, bKash/Nagad payment, and a panel simple enough for VPS
  owners who cannot manage a server by hand. Global customers get the same
  product in English with card payment.

### Target customers

1. BD freelancers/agencies running client WordPress sites on cheap VPSs.
2. Indie developers/self-hosters who want n8n, Nextcloud, Ghost, Uptime
   Kuma etc. without maintaining Docker by hand.
3. Small teams with 2–10 VPSs who need one dashboard, backups and alerts.
4. Later: developers who want git-push deploys on their own VPS (mini-PaaS).

## What Phase 0/1 already built — reused unchanged

The pivot changes templates and UI language, not the engine:

| Existing piece | Reuse in the VPS panel |
|---|---|
| Go agent + outbound WebSocket channel (heartbeat, commands, console/stats events, reconnect/backoff) | Unchanged — it is how the panel drives a customer VPS |
| Docker lifecycle in agent (Engine API: create/start/stop/restart/kill/remove, volumes, port allocation, RAM/CPU/pids limits, cap-drop, log streaming, stdin) | Unchanged — an "app" is the same container lifecycle |
| PostgreSQL store, embedded migrations/seeds, in-memory dev fallback | Unchanged; new tables arrive as new migrations |
| Auth, sessions, plan-limit enforcement, audit log | Unchanged; limits re-labelled (VPS/apps) |
| Billing schema (`subscriptions`, `invoices`, `payments` with `gateway` + `currency`) | Unchanged; gateway code lands in Phase 4 |
| Customer/admin panel shell (Next.js), server wizard + live console page | Re-labelled/extended into apps, domains, databases |
| Minecraft template seed | **Replaced** in Phase 2 by the app catalog below |

## Terminology

| Old (game panel) | New (VPS panel) | Notes |
|---|---|---|
| Node | **VPS** (UI) / node (code, for now) | One connected customer machine |
| Server | **App / service** | One Docker container (or compose stack) on a VPS |
| Template | **One-click app** | Catalog entry with image/compose, env, volumes |
| Allocation | **Port / domain** | Apps get a domain via reverse proxy; raw ports for databases |
| Console | **Logs / terminal** | Log stream exists; web terminal in Phase 3 |
| Subuser | **Team member** | Same permission model, later phase |

Code identifiers (`servers` table, `/servers` API) keep their names until a
planned rename migration in Phase 2 — UI copy changes first, schema rename
only where it is cheap and safe.

## Feature map

### Customer panel

- **My VPS:** connect via join token + install command, health/capacity,
  agent version + update, rename/remove, plan-limit display.
- **Apps:** create from catalog or custom Docker image, start/stop/restart,
  resource limits, env vars, logs, stats, delete (with volume choice).
- **Domains + auto SSL:** attach a domain to an app; a reverse proxy
  (Caddy — automatic HTTPS via Let's Encrypt, simplest config) runs on the
  customer VPS, managed by the agent. DNS guidance in-panel (A record to
  the VPS IP). Traefik is the fallback if Caddy limits bite.
- **Databases:** one-click MySQL / PostgreSQL / Redis / MongoDB with
  generated credentials, connection string shown once, optional public
  port (off by default, firewall-gated), backup hooks.
- **One-click app store:** catalog below; each entry declares image or
  compose shape, ports, volumes, env vars with defaults/secrets, and
  whether it needs a domain and/or a database.
- **File manager:** browse/edit/upload inside an app's volume (Phase 3).
- **Web terminal:** browser shell into a container, later into the VPS
  host via the agent with strict audit (Phase 3).
- **Firewall / SSH keys:** manage UFW rules and authorized_keys through
  the agent; sensible defaults (22/80/443 + app ports) (Phase 3).
- **Backups:** scheduled volume/database backups to S3-compatible storage
  (ours or customer's bucket), one-click restore, retention by plan
  (Phase 3).
- **Monitoring + alerts:** CPU/RAM/disk/app-down alerts via Telegram and
  email; uptime history (Phase 3).
- **Cron jobs:** scheduled commands inside an app (Phase 3).
- **Git deploy (later):** connect GitHub, build on the VPS, deploy on push
  — the mini-PaaS step, after the core is stable.

### Admin panel (platform owner)

Users, connected VPS/apps oversight, abuse suspend, catalog management,
plans, payments/invoices, support tickets, announcements, audit logs,
system settings. (Shell exists; completion in Phase 4.)

## One-click catalog v1

Multi-container apps (WordPress+DB, Nextcloud+DB) need compose-style
stacks; Phase 2 extends the template model from single container to a
small stack definition. Ports are container ports — public access goes
through the reverse proxy unless noted.

| App | Image / stack | Port | Volumes | Key env |
|---|---|---|---|---|
| WordPress | `wordpress:latest` + `mysql:8` (or MariaDB) | 80 | `wp-content`, db data | `WORDPRESS_DB_*`, generated DB password |
| n8n | `n8nio/n8n:latest` | 5678 | `~/.n8n` | `N8N_HOST`, `WEBHOOK_URL`, `GENERIC_TIMEZONE=Asia/Dhaka` default |
| Nextcloud | `nextcloud:latest` + `postgres:16` (or MariaDB) | 80 | data dir, db data | `POSTGRES_*`, `NEXTCLOUD_TRUSTED_DOMAINS` |
| Ghost | `ghost:latest` (+ MySQL optional; SQLite default) | 2368 | content dir | `url` (domain), `database__*` |
| Uptime Kuma | `louislam/uptime-kuma:latest` | 3001 | data dir | — |
| Static site / Nginx | `nginx:alpine` | 80 | site files (file manager / upload) | — |
| Node.js app | `node:20-alpine` (custom command / later git deploy) | 3000 (configurable) | app dir | `PORT`, user env vars |
| MySQL | `mysql:8` | 3306 (private by default) | db data | `MYSQL_ROOT_PASSWORD` (generated), `MYSQL_DATABASE/USER/PASSWORD` |
| PostgreSQL | `postgres:16` | 5432 (private by default) | db data | `POSTGRES_DB/USER/PASSWORD` (generated) |
| Redis | `redis:7` | 6379 (private by default) | data dir | `requirepass` (generated) |

Catalog rules: pinned major versions (no silent breaking upgrades),
generated secrets never shown twice, every app declares RAM/CPU defaults,
and each catalog entry is boot-tested on a real VPS before listing.

## Revised phases

### Phase 2 — VPS core
Rename/replace the Minecraft seed with generic app templates (catalog v1,
single-container first, stack support for WordPress/Nextcloud), reverse
proxy + domain + auto SSL on the customer VPS, databases as first-class
apps, UI re-labelled VPS/apps, install-agent script served by the panel.
**Done when:** on a real VPS, a customer connects the VPS, installs
WordPress and n8n from the catalog, attaches domains with working HTTPS,
and creates a PostgreSQL database — all from the panel, no SSH.

### Phase 3 — Files, terminal, backups, monitoring
File manager, web terminal, scheduled S3 backups + restore, monitoring
with Telegram/email alerts, firewall/SSH-key management, cron jobs,
team members/permissions.
**Done when:** a customer can edit a site file, open a terminal, restore
yesterday's backup, and gets a Telegram alert when an app goes down.

### Phase 4 — Billing + admin completion
bKash/Nagad (BDT) and Stripe (USD) checkout + webhooks/IPN, subscriptions,
invoices, grace period → downgrade to Free limits, admin panel completion
(catalog, plans, payments, tickets, announcements).
**Done when:** a BD customer upgrades with bKash and a global customer
with a card, limits lift automatically, and a failed renewal downgrades
without deleting data.

### Phase 5 — Hardening + launch
mTLS certificate issuance/rotation at join, signed agent releases +
auto-update, rate limits, 2FA/email verification, security review
(container isolation, SSRF, path confinement), docs/help in Bangla +
English, deploy panel + landing to `zone.omeluvo.online`, beta invites.
**Done when:** a stranger can sign up, pay, connect a VPS and run an app
with HTTPS without owner help.

(Phase 0 foundation and Phase 1 vertical slice are done and merged; see
`docs/PHASE0.md` / `docs/PHASE1.md`. Real-Docker boot on a VPS is still
unverified and is the first Phase 2 acceptance gate.)

## Pricing (draft, unapproved)

Unchanged from Phase 0 and **not yet approved**: Free = 1 VPS, 3 apps;
Pro draft $4.99/mo · ৳599/mo = 3 VPS, 15 apps; Team draft $12.99/mo ·
৳1499/mo = 10 VPS, 50 apps. Exact prices, backup quotas and alert limits
per plan are an open decision before Phase 4.

## Risks

- **Reverse-proxy conflicts:** a customer VPS may already run Nginx/Apache
  on 80/443. The agent must detect occupied ports and refuse/warn clearly
  instead of breaking their existing sites; offer proxy-less mode (raw
  ports) as fallback.
- **Docker prerequisite:** the install script must install Docker on a
  bare VPS (or detect and guide). Supported-OS list bounds this risk.
- **Support burden:** BYOS means broken customer VPSs look like our bugs.
  In-panel diagnostics (agent/Docker/proxy health), Bangla help docs and
  clear responsibility boundaries in ToS are product features, not extras.
- **Stripe eligibility:** merchant/payout eligibility for a Bangladesh-
  based owner must be verified; fallback is Paddle/Lemon Squeezy as
  merchant-of-record behind the same payment abstraction.
- **bKash/Nagad merchant accounts** must be arranged by the owner before
  Phase 4; manual-renewal flow if auto-debit is unavailable.
- **Security blast radius:** the agent runs as root on customer machines.
  Signed commands, mTLS issuance (Phase 5), least-privilege container
  defaults and audit logs are launch blockers, not polish.
- **Catalog rot:** upstream images change; pinned majors + boot tests per
  catalog entry before listing/upgrading.

## Open decisions

1. Exact plan prices in BDT + USD (and backup/alert quotas per plan).
2. Final catalog v1 list (the table above is the proposal).
3. Supported OS list for the agent install script (proposal: Ubuntu
   22.04/24.04, Debian 12 first).
4. Reverse proxy choice confirmation: Caddy (recommended) vs Traefik.
5. Backup storage: our S3 bucket (plan quota) vs customer's own bucket,
   or both.
