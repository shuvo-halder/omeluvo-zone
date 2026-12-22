# Omeluvo Zone Agent (Phase 0)

Runs on the **customer's own VPS** (BYOS). Go 1.23, standard library only.

On first start it exchanges a single-use join token for a node ID + agent
credential, persists them to a state file (mode `0600`), then heartbeats to
the panel at the server-provided interval (15s). Restarts reuse the saved
credential — no new join token needed. If the panel rejects the credential
(401), the agent exits with instructions to delete the state file and
re-join.

## Install (shape)

The panel returns this command when a customer creates a join token:

```bash
curl -sSL <PANEL_PUBLIC_URL>/install-agent.sh | sudo bash -s -- --panel <PANEL_PUBLIC_URL> --token <join_token>
```

`install-agent.sh` (Phase 1) will download the agent binary, install it as a
systemd service, and start it with those flags. Until then, run it manually:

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

## Phase 1 TODO

- Docker management: create/start/stop/restart game-server containers,
  resource limits per plan, console streaming, file access
- Receive commands from the panel (poll or websocket) and report results
- Self-update, systemd unit + `install-agent.sh`
- Disk/memory usage (not just totals), per-server stats
