# Omeluvo Zone — Phase 3 (files, terminal, backups, monitoring, cron)

Phase 3 adds panel depth on top of the Phase 2 VPS core: a file manager
and web terminal per app, scheduled/manual backups with restore,
monitoring history with Telegram/email alerts, and per-app cron jobs.
Design principle unchanged: the panel only talks to the agent; the agent
(running as root/systemd on the customer VPS) does all host work.

## What was built

### Request/response over the agent channel
Phase 3 actions need answers, not fire-and-forget events. The hub gained
`SendRequest` (command ID → waiter channel, timeout) and commands carry a
JSON `payload`; agents reply `command_result` with `data`. Actions:
`file_op`, `backup_create/restore/delete/download`, `exec_command`,
`terminal_start/input/resize/close`. Terminal output streams back as
`terminal_data` events routed to the one browser session.

### File manager
- Agent resolves the app volume's host mountpoint via the Docker Engine
  API (`GET /volumes/{name}`) and operates inside it with
  `internal/files`: list/read/write/upload/download/delete/rename/mkdir.
- Confinement is strict: `..` segments rejected, every existing ancestor
  symlink-resolved and checked to stay inside the volume, writes
  re-resolved after `MkdirAll`, root deletion refused. Editor limit 1 MB,
  upload/download limit 50 MB, binary files refused in the editor.
- API: `POST /api/v1/apps/{id}/files` (owner-only, mutations audited).
  Panel: volume picker, breadcrumbs-by-path, text editor, upload/download.
- Agent WebSocket messages are capped at 8 MiB both directions
  (audit #69). Large payloads are chunked under the cap: file
  upload/download in 768 KiB chunks (panel splits/reassembles, agent
  appends to a temp file renamed into place; small uploads keep the
  legacy single-message op for older agents, chunked transfer needs an
  updated agent), backup download in 512 KiB chunks, terminal/console
  streams in small frames with console lines truncated at 64 KiB.

### Web terminal
Browser WS → API → agent WS → Docker exec (TTY) into the app's **main
container** (`bash` if present, else `sh`), xterm.js in the panel, resize
forwarding, 30-minute session timeout, audit on start/stop. Host (VPS)
shell is **deferred** — container shell is the safe default; the roadmap's
"later into the VPS host with strict audit" stays a later phase.

### Backups
- Manual + scheduled (cron) backups of **all app volumes** as tar.gz,
  plus a database dump (`mysqldump`/`mariadb-dump`/`pg_dumpall` via exec)
  under `_dumps/` when a MySQL/PostgreSQL service is running.
- Targets: local on the VPS (`OZ_BACKUP_DIR`, default
  `/var/lib/omeluvo-zone/backups`, 0600 files) or the customer's own
  S3-compatible bucket (minimal SigV4 path-style client in the agent;
  works with AWS/R2/B2/MinIO shapes). Large S3 backups use multipart
  upload (8 MiB parts default, `OZ_S3_PART_SIZE_MB` on the agent;
  per-part retry, abort on failure); small ones single PUT (audit #10).
- Backup download: S3 backups return a 15-minute presigned GET URL
  (browser downloads straight from the bucket); local backups stream
  chunk-by-chunk agent → panel → browser with no size cap and no
  whole-file buffering (audit #10).
- Restore stops the stack, validates the whole archive first (tar
  listing parses to EOF, no absolute/`..` traversal or escaping links,
  total uncompressed size ≤ 20 GiB, ≤ 1M entries) and only then wipes +
  extracts volumes (hardlinks/devices never restored), restarts. A
  corrupt or malicious archive never destroys current data (audit #69).
- Retention by plan (`plans.backup_limit`: Free 3 / Pro 10 / Team 30,
  migration 0004): oldest completed backups pruned after each success.
- S3 secret key + Telegram token are encrypted at rest with AES-256-GCM
  when `SECRET_ENCRYPTION_KEY` is set on the API. **Without the key they
  are stored base64-obfuscated only** (`plain:` prefix) — set the key in
  production. Generated app secrets from Phase 2 remain plaintext JSON
  (encryption still Phase 5).

### Monitoring + alerts
- Agent heartbeat (15 s) now carries host metrics (CPU% from `/proc/stat`
  deltas, memory from `/proc/meminfo`, disk % from statfs) and per-app
  stats for running managed containers.
- API stores time-series in `metrics` (7-day retention, pruned by the
  scheduler), panel charts CPU/memory for app (and VPS via API).
- Alert rules: VPS offline (no heartbeat 3+ min), disk > 85%, CPU/memory
  > 90% sustained over 3 samples, app down (online → offline/error).
  1-hour dedup per rule+target. Delivery: Telegram Bot API and/or SMTP
  email (`SMTP_HOST/PORT/USER/PASSWORD/FROM` env). With no channel
  configured the alert is stored as `queued` — visible in the panel,
  honestly not delivered. Test-alert button in Settings.

### Cron jobs
Per-app scheduled `command` (exec `sh -c` in main container, output +
exit code recorded) or `restart`. 5-field cron with ranges/steps/lists
(Vixie dom/dow semantics), validated at create, run history kept.
Scheduler ticks every 30 s in the API (also drives backup schedules,
metrics pruning, offline checks); next-run is advanced before execution
so slow jobs cannot double-fire.

### Schema
Migration `0004_phase3.sql` (+ embedded copy): `plans.backup_limit`,
backups extended (owner/node/size_bytes/error/completed_at), plus
`backup_schedules`, `storage_settings`, `metrics`, `alert_settings`,
`alerts`, `cron_jobs`, `cron_runs`.

## Verification evidence

- `gofmt` clean; `go vet ./...`, `go test ./...`, `go build ./...` pass in
  `apps/api` and `apps/agent`.
- Agent unit tests: file confinement (traversal, planted symlink escape,
  internal symlink OK, root delete refused), backup archive/extract
  round-trip with stale-file wipe, fake-Docker-daemon flow: create stack →
  file write/list/read → traversal rejected → backup_create → delete →
  backup_restore → file back → exec_command output.
- API tests: cron parser (steps/ranges/weekday/month, invalid rejected);
  fake-agent Phase 3 flow: file list, backup create (wait) + list +
  restore, backup schedule, cron create + scheduler tick fires it and
  records a completed run, heartbeat metrics ingest (VPS + app), disk
  alert dedup (2 heartbeats → 1 alert), Telegram test alert delivered to a
  fake Bot API with the token stored `enc:v1:`-encrypted.
- **Real PostgreSQL 16**: migrations 0001–0004 applied on a fresh cluster,
  plan backup limits seeded, idempotent re-open (`TestPostgresStoreLive`).
- **Live E2E**: real API (Postgres) + real agent binary + fake Docker
  daemon → register → join VPS → WordPress app → file write/list →
  backup completed on disk → delete file → restore → content back →
  heartbeat metrics ingested for app + VPS. `E2E_OK`.
- Web: `npm run build` passes (18 routes; xterm.js lazy-loaded in the
  terminal panel, CSS in root layout).

## Honest gaps / unverified

- **Real Docker daemon still unverified** (no Docker in the build VM):
  volume mountpoint access as root, exec TTY behaviour, DB dump commands
  inside real images, and large-volume backup performance need the first
  real-VPS run. Same gate as Phase 2.
- No real S3 bucket tested (SigV4 + multipart + presigned URLs are
  verified against a fake S3 server only); first customer bucket
  (R2/B2/AWS) must confirm, including multipart ETag handling.
- Restore of a >500MB backup is untested (streaming extract exists;
  performance/disk behaviour needs the real-VPS run).
- Email alerts need operator SMTP; without it they queue. Telegram needs
  the customer to create a bot and start a chat with it first.
- Host terminal, firewall/SSH-key management and team members (roadmap
  Phase 3 list) are **not** in this phase — deferred, not forgotten.
- Metrics are 15 s samples with 7-day retention; no downsampling yet.
- `install-agent.sh` still not served; agent install remains manual.
