#!/usr/bin/env bash
# Back up the Omeluvo Zone panel database (production compose stack).
#
#   scripts/backup-panel-db.sh [backup-dir]
#
# Writes omeluvo-zone-YYYYMMDD-HHMMSS.sql.gz and prunes files older than
# RETENTION_DAYS (default 14). Run from cron on the panel VPS, e.g.:
#   15 3 * * *  cd /opt/omeluvo-zone && scripts/backup-panel-db.sh /var/backups/omeluvo-zone
# Copy backups OFF the VPS (rclone/scp) — a backup on the same disk is
# not a backup. Restore: see docs/DEPLOY.md.
set -euo pipefail

BACKUP_DIR="./backups"
[[ "${1:-}" != "--dry-run" && -n "${1:-}" ]] && BACKUP_DIR="$1"
RETENTION_DAYS="${RETENTION_DAYS:-14}"
COMPOSE_FILE="${COMPOSE_FILE:-docker-compose.prod.yml}"
ENV_FILE="${ENV_FILE:-.env.production}"

if [[ "${1:-}" == "--dry-run" ]]; then
  echo "[dry-run] would pg_dump via: docker compose -f $COMPOSE_FILE --env-file $ENV_FILE exec -T postgres pg_dump -U omeluvo omeluvo_zone"
  echo "[dry-run] target dir: $BACKUP_DIR, retention: ${RETENTION_DAYS} days"
  exit 0
fi

mkdir -p "$BACKUP_DIR"
STAMP="$(date +%Y%m%d-%H%M%S)"
OUT="$BACKUP_DIR/omeluvo-zone-$STAMP.sql.gz"

docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" exec -T postgres \
  pg_dump -U omeluvo omeluvo_zone | gzip > "$OUT.tmp"
mv "$OUT.tmp" "$OUT"
echo "wrote $OUT ($(du -h "$OUT" | cut -f1))"

find "$BACKUP_DIR" -name 'omeluvo-zone-*.sql.gz' -mtime "+$RETENTION_DAYS" -delete
