# Real-VPS acceptance test (issue #7) — 2026-12-23

Test VPS: RHEL 9.4, 2 CPU, 3.6GB RAM, Docker 29.10.2, SELinux enforcing,
firewalld running. Panel + agent on the same machine.
Domain: zone.omeluvo.online (DNS A record pre-existing).

## Passed

- Panel deploy via `docker-compose.prod.yml`: api (healthy), postgres
  (healthy), web, caddy. `/healthz` ok, version 0.6.0, database ok.
- Let's Encrypt certificate issued by Caddy after inbound 80/443 opened
  in the cloud firewall (Azure NSG). https://zone.omeluvo.online live.
- Agent install via served `install-agent.sh` on RHEL 9.4 (dnf path,
  firewalld 80/443, SELinux restorecon, systemd `zone-agent` active).
  Binary supplied via `--binary-url` + `--checksum` (no GitHub release
  published yet, issue #21). Agent registered, node online, capacity
  reported (2 CPU / 3654MB), WSS channel connected. Token auth only —
  agent mTLS not configured on this panel (`mtls_issuance:false`).
- n8n one-click deploy: installing -> online, HTTP 200 on host port
  20000. Power restart -> online again, HTTP 200.
- WordPress + MySQL stack deploy: online, HTTP 302 to installer on
  host port 20001, MySQL not published on host (private), per-service
  status db+wordpress running/ready, live stats returned.
- File manager list on the WordPress volume.
- Backup: manual backup completed (23.8MB, local storage).
  Restore: marker file created after backup was gone after restore,
  WordPress back online (HTTP 302).

## Bugs found and fixed during the test

1. API container took Caddy's pinned proxy IP (172.28.0.2) so Caddy
   could not start. Fixed by pinning API to 172.28.0.3
   (`407ce87`, merged in PR #26).
2. Served install script rejected its own panel URL: the placeholder
   replacement also rewrote the literal placeholder comparison.
   Fixed by templating only the first occurrence (`95da38b`).
3. Power start on a partial stack (main container missing after a
   failed create) reported degraded instead of recreating.
   Fixed: missing service on start/restart recreates the stack,
   volumes kept (agent `channel.go`).

## Environment limits hit (not product bugs)

- `/var` is only 8GB on this VPS: Docker build cache (4GB) filled it
  and the first WordPress image pull failed with "no space left".
  After `docker builder prune`, deploy succeeded. A production panel
  VPS needs a much larger disk; also prune build cache after deploys.
- Public app ports (20000/20001) are not reachable from the internet:
  the cloud firewall only allows 22/80/443. Apps are reachable via
  domain + Caddy (80/443) or by opening the port range in the NSG.
- `test.omeluvo.online` has no DNS record (NXDOMAIN), so the
  domain-attach + per-app HTTPS test could not run. Add an A record
  to the VPS IP to test it; panel-domain LE already proves Caddy/ACME.

## Still unverified

- Per-app domain attach + HTTPS (needs DNS record above).
- Agent mTLS: configured 2026-12-23 (phase 6) — CA generated on the
  panel VPS, `mtls_issuance:true`, agent rotated its client
  certificate (expires 2027-12-23) and reconnected over WSS.
- Panel DB backup: `scripts/backup-panel-db.sh` run verified (32K
  dump) and installed in root cron daily 03:15 UTC. Off-VPS copy
  still to arrange.
- S3 backup storage, payment gateways (merchant accounts, issue #22).
- Install script downloading the agent from GitHub Releases
  (needs release tag, issue #21).

## VPS console (host PTY) — added after acceptance

Full interactive root shell per VPS: Dashboard -> My VPS -> Host tools
(owner enables opt-in) -> VPS Console -> Connect console. Agent spawns
a login shell on a real PTY (`host_terminal_*` actions, stdlib-only
/dev/ptmx ioctls); panel gates owner/admin + opt-in + single-use
`host-terminal` WS ticket, audits `host.console.start/stop`, 30-minute
session cap, max 4 concurrent sessions per agent. Verified by agent
PTY test (echo marker, /dev/pts, winsize/resize) and API fake-agent
WS round-trip test; real-VPS check still to do after deploy.
