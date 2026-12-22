# Omeluvo Zone Agent

Runs on the **customer's own VPS** (BYOS). Go 1.23, standard library only.

On first start it exchanges a single-use join token for a node ID + agent
credential, persists them to a state file (mode `0600`), then heartbeats to
the panel at the server-provided interval (15s). Restarts reuse the saved
credential — no new join token needed. If the panel rejects the credential
(401), the agent exits with instructions to delete the state file and
re-join.

## Install

The panel returns this command when a customer creates a join token:

```bash
curl -sSL <PANEL_PUBLIC_URL>/install-agent.sh | sudo bash -s -- --panel <PANEL_PUBLIC_URL> --token <join_token>
```

`install-agent.sh` (served by the panel at `/install-agent.sh`, source in
`scripts/install-agent.sh`) checks the OS (Ubuntu 22.04/24.04, Debian 12),
installs Docker from the official apt repo if missing, downloads the agent
binary from the GitHub release (checksum-verified when `--checksum` is
given), writes `/etc/omeluvo-zone/agent.env` (0600) and a `zone-agent`
systemd unit, and starts it. Re-running upgrades in place and keeps the
saved credential. `--uninstall` removes it (`--purge` also deletes state).
Manual run for development:

```bash
cd apps/agent
go build -o omeluvo-agent ./cmd/agent

# first run (join token from the panel):
./omeluvo-agent --panel http://localhost:8080 --token <join_token>

# later runs (saved credential is reused):
./omeluvo-agent
```

## Flags / env

| Flag | Env | Default | Purpose |
|---|---|---|---|
| `--panel` | `PANEL_URL` | saved state, else `http://localhost:8080` | Panel base URL |
| `--token` | `JOIN_TOKEN` | — | Single-use join token (first run only) |
| `--state` | — | `~/.omeluvo-zone/agent.json` | Persisted node ID + agent token |

Reported to the panel: hostname, OS/arch, CPU cores (`runtime.NumCPU`),
total memory (`/proc/meminfo`), root-disk size (`statfs`, Linux).
Best-effort — unsupported values are sent as `0`. Logs are structured
(`log/slog`); SIGINT/SIGTERM shut down gracefully.

A simple `Dockerfile` is included for local testing only — in production
the agent runs directly on the host.

## Layout

```
cmd/agent/main.go       flags/env, state persistence, register + heartbeat loop
internal/sysinfo/       hostname / OS / arch / CPU / memory / disk collection
internal/client/        panel API client (register, heartbeat)
```

## Notes

- Manages Docker app stacks on the VPS (create/start/stop/restart, Caddy
  reverse proxy, files, backups, terminal, metrics) over an outbound
  WebSocket to the panel; see `docs/PHASE1.md`–`docs/PHASE3.md`.
- Release binaries: `scripts/build-agent-release.sh` (linux amd64/arm64 +
  sha256sums), published by the `release.yml` workflow on version tags.
