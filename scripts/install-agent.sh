#!/usr/bin/env bash
# Omeluvo Zone agent installer.
#
#   curl -sSL https://zone.omeluvo.online/install-agent.sh | sudo bash -s -- \
#     --panel https://zone.omeluvo.online --token <join-token>
#
# Idempotent: re-running upgrades the binary and restarts the service; the
# saved agent credential in /var/lib/omeluvo-zone/agent.json is kept, so a
# fresh join token is only needed on first install. Passing --token on a
# re-run is an explicit re-join (e.g. after agent-token rotation or
# revocation): the saved state is backed up and cleared so the agent
# re-registers with the new token instead of crash-looping on the dead
# credential.
#
# Options:
#   --panel URL        Panel base URL (or PANEL_URL env)
#   --token TOKEN      Single-use join token (or JOIN_TOKEN env, first run)
#   --version TAG      Agent release tag, e.g. v0.6.0 (or AGENT_VERSION;
#                      default: latest GitHub release)
#   --binary-url URL   Direct agent binary URL (or AGENT_BINARY_URL);
#                      overrides the GitHub release download
#   --checksum SHA256  Expected sha256 of the binary (or AGENT_SHA256);
#                      verified before install when provided
#   --skip-docker      Do not install Docker even if missing
#   --uninstall        Stop and remove the agent (keeps state; add --purge
#                      to also delete state and backups dir)
#   --purge            With --uninstall: delete /var/lib/omeluvo-zone too
#   --dry-run          Print what would happen; change nothing
#
# Supported: Ubuntu 22.04 / 24.04, Debian 12, RHEL/Rocky/AlmaLinux/CentOS 9 (amd64 + arm64).
set -euo pipefail

PANEL_URL="${PANEL_URL:-__OZ_PANEL_URL__}"
JOIN_TOKEN="${JOIN_TOKEN:-}"
AGENT_VERSION="${AGENT_VERSION:-latest}"
AGENT_BINARY_URL="${AGENT_BINARY_URL:-}"
AGENT_SHA256="${AGENT_SHA256:-}"
AGENT_REPO="${OZ_AGENT_REPO:-shuvo-halder/omeluvo-zone}"
SKIP_DOCKER=0
UNINSTALL=0
PURGE=0
DRY_RUN="${OZ_DRY_RUN:-0}"

BIN_PATH="/usr/local/bin/zone-agent"
STATE_DIR="/var/lib/omeluvo-zone"
ETC_DIR="/etc/omeluvo-zone"
UNIT_PATH="/etc/systemd/system/zone-agent.service"

while [ $# -gt 0 ]; do
  case "$1" in
    --panel) PANEL_URL="$2"; shift 2 ;;
    --token) JOIN_TOKEN="$2"; shift 2 ;;
    --version) AGENT_VERSION="$2"; shift 2 ;;
    --binary-url) AGENT_BINARY_URL="$2"; shift 2 ;;
    --checksum) AGENT_SHA256="$2"; shift 2 ;;
    --skip-docker) SKIP_DOCKER=1; shift ;;
    --uninstall) UNINSTALL=1; shift ;;
    --purge) PURGE=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) sed -n '2,33p' "$0" 2>/dev/null || true; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

log() { echo "[omeluvo-zone] $*"; }
# run executes a command, or only prints it in dry-run mode.
run() {
  if [ "$DRY_RUN" = "1" ]; then
    echo "[dry-run] $*"
  else
    "$@"
  fi
}

# --- uninstall -------------------------------------------------------------
if [ "$UNINSTALL" = "1" ]; then
  log "uninstalling zone-agent"
  run systemctl disable --now zone-agent || true
  run rm -f "$UNIT_PATH" "$BIN_PATH"
  if [ -n "$JOIN_TOKEN" ] && [ -f "$STATE_DIR/agent.json" ]; then
  log "join token provided: clearing saved agent state (backup: agent.json.bak) so the agent re-registers"
  run cp -f "$STATE_DIR/agent.json" "$STATE_DIR/agent.json.bak"
  run rm -f "$STATE_DIR/agent.json"
fi
run systemctl daemon-reload || true
  if [ "$PURGE" = "1" ]; then
    run rm -rf "$STATE_DIR" "$ETC_DIR"
    log "state purged"
  else
    log "kept state in $STATE_DIR (use --purge to delete)"
  fi
  exit 0
fi

# --- preflight -------------------------------------------------------------
if [ "$DRY_RUN" != "1" ] && [ "$(id -u)" != "0" ]; then
  echo "error: run as root (sudo)" >&2
  exit 1
fi

OS_ID="unknown"; OS_VERSION="unknown"; OS_CODENAME=""
if [ -r /etc/os-release ]; then
  # shellcheck disable=SC1091
  . /etc/os-release
  OS_ID="${ID:-unknown}"; OS_VERSION="${VERSION_ID:-unknown}"
  OS_CODENAME="${VERSION_CODENAME:-}"
fi
OS_FAMILY="deb"
case "$OS_ID:$OS_VERSION" in
  ubuntu:22.04|ubuntu:24.04|debian:12) ;;
  rhel:9*|rocky:9*|almalinux:9*|centos:9*) OS_FAMILY="rhel" ;;
  *)
    if [ "$DRY_RUN" = "1" ]; then
      log "warning: $OS_ID $OS_VERSION is not in the supported list (Ubuntu 22.04/24.04, Debian 12, RHEL-family 9) — dry-run continues"
    else
      echo "error: unsupported OS $OS_ID $OS_VERSION; supported: Ubuntu 22.04/24.04, Debian 12, RHEL/Rocky/AlmaLinux/CentOS 9" >&2
      exit 1
    fi
    ;;
esac

case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "error: unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac

if [ -z "$PANEL_URL" ] || [ "$PANEL_URL" = "__OZ_PANEL_URL__" ]; then
  echo "error: --panel URL is required" >&2
  exit 2
fi
PANEL_URL="${PANEL_URL%/}"

if [ ! -f "$STATE_DIR/agent.json" ] && [ -z "$JOIN_TOKEN" ] && [ "$DRY_RUN" != "1" ]; then
  echo "error: first install needs --token <join-token> (generate one in the panel: My VPS -> Add VPS)" >&2
  exit 2
fi

log "installing zone-agent ($ARCH) for panel $PANEL_URL on $OS_ID $OS_VERSION"

# --- Docker ----------------------------------------------------------------
if command -v docker >/dev/null 2>&1; then
  log "Docker already installed: $(docker --version 2>/dev/null || echo present)"
elif [ "$SKIP_DOCKER" = "1" ]; then
  log "Docker missing but --skip-docker given; apps will fail until Docker is installed"
elif [ "$OS_FAMILY" = "rhel" ]; then
  log "installing Docker from the official Docker CE dnf repository"
  # Docker publishes a RHEL repo and a CentOS repo; Rocky/Alma/CentOS
  # use the CentOS one (same EL9 packages).
  DOCKER_REPO="rhel"; [ "$OS_ID" != "rhel" ] && DOCKER_REPO="centos"
  run dnf -y install dnf-plugins-core
  if [ "$DRY_RUN" = "1" ]; then
    echo "[dry-run] dnf config-manager --add-repo https://download.docker.com/linux/$DOCKER_REPO/docker-ce.repo"
  else
    dnf config-manager --add-repo "https://download.docker.com/linux/$DOCKER_REPO/docker-ce.repo"
  fi
  run dnf -y install docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
  run systemctl enable --now docker
else
  log "installing Docker from the official Docker apt repository"
  run apt-get update
  run apt-get install -y ca-certificates curl gnupg
  run install -m 0755 -d /etc/apt/keyrings
  if [ "$DRY_RUN" = "1" ]; then
    echo "[dry-run] curl -fsSL https://download.docker.com/linux/$OS_ID/gpg -o /etc/apt/keyrings/docker.asc"
    echo "[dry-run] write /etc/apt/sources.list.d/docker.list (stable, $OS_CODENAME)"
  else
    curl -fsSL "https://download.docker.com/linux/$OS_ID/gpg" -o /etc/apt/keyrings/docker.asc
    chmod a+r /etc/apt/keyrings/docker.asc
    echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/$OS_ID $OS_CODENAME stable" \
      > /etc/apt/sources.list.d/docker.list
  fi
  run apt-get update
  run apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
  run systemctl enable --now docker
fi

# firewalld (RHEL family): Docker manages its own chains for published
# app ports, but 80/443 for the domain reverse proxy (Caddy container)
# must be allowed explicitly. Runs even when Docker was pre-installed.
if [ "$OS_FAMILY" = "rhel" ] && command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
  log "firewalld running: opening 80/443 for app domains"
  run firewall-cmd --permanent --add-service=http
  run firewall-cmd --permanent --add-service=https
  run firewall-cmd --reload
fi

# --- agent binary ------------------------------------------------------------
if [ -z "$AGENT_BINARY_URL" ]; then
  if [ "$AGENT_VERSION" = "latest" ]; then
    AGENT_BINARY_URL="https://github.com/$AGENT_REPO/releases/latest/download/zone-agent-linux-$ARCH"
  else
    AGENT_BINARY_URL="https://github.com/$AGENT_REPO/releases/download/$AGENT_VERSION/zone-agent-linux-$ARCH"
  fi
fi
log "downloading agent: $AGENT_BINARY_URL"

TMP_BIN="$(mktemp)"
trap 'rm -f "$TMP_BIN"' EXIT
if [ "$DRY_RUN" = "1" ]; then
  echo "[dry-run] curl -fsSL $AGENT_BINARY_URL -o $TMP_BIN"
  [ -n "$AGENT_SHA256" ] && echo "[dry-run] verify sha256 $AGENT_SHA256"
  echo "[dry-run] install -m 0755 $TMP_BIN $BIN_PATH"
else
  curl -fsSL "$AGENT_BINARY_URL" -o "$TMP_BIN"
  if [ -n "$AGENT_SHA256" ]; then
    echo "$AGENT_SHA256  $TMP_BIN" | sha256sum -c - >/dev/null \
      || { echo "error: checksum mismatch for downloaded agent binary" >&2; exit 1; }
    log "checksum verified"
  fi
  install -m 0755 "$TMP_BIN" "$BIN_PATH"
fi

# --- config + systemd unit ---------------------------------------------------
run install -d -m 0700 "$STATE_DIR" "$ETC_DIR"
if [ "$DRY_RUN" = "1" ]; then
  echo "[dry-run] write $ETC_DIR/agent.env (PANEL_URL, JOIN_TOKEN; mode 0600)"
  echo "[dry-run] write $UNIT_PATH"
else
  umask 077
  {
    echo "PANEL_URL=$PANEL_URL"
    # The join token is single-use. The agent records a hash of the
    # consumed token, so this persisted value is ignored on restart;
    # only a different token triggers re-registration.
    echo "JOIN_TOKEN=$JOIN_TOKEN"
  } > "$ETC_DIR/agent.env"
  chmod 600 "$ETC_DIR/agent.env"
  cat > "$UNIT_PATH" <<'UNIT'
[Unit]
Description=Omeluvo Zone agent (connects this VPS to the Omeluvo Zone panel)
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=/etc/omeluvo-zone/agent.env
ExecStart=/usr/local/bin/zone-agent --state /var/lib/omeluvo-zone/agent.json
WorkingDirectory=/var/lib/omeluvo-zone
Restart=always
RestartSec=5
# The agent manages Docker on this machine, so it runs as root.
User=root
NoNewPrivileges=false
ProtectSystem=full
# /usr/local/bin must stay writable so the agent can self-update
# (download + atomic rename over its own binary; ProtectSystem=full
# would otherwise mount /usr read-only for the service).
ReadWritePaths=/var/lib/omeluvo-zone /usr/local/bin

[Install]
WantedBy=multi-user.target
UNIT
fi

# SELinux (RHEL family, enforcing): label the binary + unit so systemd
# can execute them; no-op elsewhere.
if command -v restorecon >/dev/null 2>&1; then
  run restorecon -v "$BIN_PATH" "$UNIT_PATH" || true
fi
if [ -n "$JOIN_TOKEN" ] && [ -f "$STATE_DIR/agent.json" ]; then
  log "join token provided: clearing saved agent state (backup: agent.json.bak) so the agent re-registers"
  run cp -f "$STATE_DIR/agent.json" "$STATE_DIR/agent.json.bak"
  run rm -f "$STATE_DIR/agent.json"
fi
run systemctl daemon-reload
run systemctl enable zone-agent
run systemctl restart zone-agent

# Verify registration instead of declaring success blindly (#50): on a
# token install the agent writes its state file only after the panel
# accepts the join token. Poll for it (and a live service); fail loudly
# with guidance if it never appears (expired/consumed token, panel
# unreachable, ...).
if [ "$DRY_RUN" = "1" ]; then
  echo "[dry-run] verify registration: poll $STATE_DIR/agent.json + systemctl is-active zone-agent (60s)"
elif [ -n "$JOIN_TOKEN" ]; then
  log "verifying registration with the panel..."
  VERIFIED=0
  for _ in $(seq 1 30); do
    if [ -f "$STATE_DIR/agent.json" ] && systemctl is-active --quiet zone-agent; then
      VERIFIED=1; break
    fi
    sleep 2
  done
  if [ "$VERIFIED" != "1" ]; then
    echo "error: agent did not register within 60s." >&2
    echo "The join token may have expired or already been used, or the panel is unreachable from this VPS." >&2
    echo "Generate a fresh token in the panel (My VPS -> Add VPS) and re-run this installer with it." >&2
    echo "--- last agent log lines ---" >&2
    journalctl -u zone-agent -n 20 --no-pager >&2 || true
    exit 1
  fi
  log "registration verified: agent state saved and service active."
fi

log "done. Check status:  systemctl status zone-agent"
log "Logs:               journalctl -u zone-agent -f"
log "The VPS should appear online in the panel within a few seconds."
