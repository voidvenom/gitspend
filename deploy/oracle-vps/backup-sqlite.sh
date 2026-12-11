#!/usr/bin/env bash
set -euo pipefail

# Online SQLite backup script for gitspend-api (safe with WAL mode).
# Install via root/gitspend cron, e.g.:
#   0 3 * * * /usr/local/bin/backup-sqlite.sh >/var/log/gitspend-backup.log 2>&1

DB_PATH="${DB_PATH:-/var/lib/gitspend-api/gitspend.db}"
BACKUP_DIR="${BACKUP_DIR:-/var/backups/gitspend-api}"
RETENTION_DAYS="${RETENTION_DAYS:-14}"
R2_REMOTE="${R2_REMOTE:-}" # Optional rclone remote:bucket path, e.g. "r2:gitspend-backups"

if ! command -v sqlite3 >/dev/null 2>&1; then
  echo "error: sqlite3 CLI is required for online .backup snapshots" >&2
  exit 1
fi

if [[ ! -f "$DB_PATH" ]]; then
  echo "error: database not found at $DB_PATH" >&2
  exit 1
fi

mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR"

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
TMP_BAK="$(mktemp "${BACKUP_DIR}/gitspend-${STAMP}.XXXXXX.db")"
OUT_GZ="${BACKUP_DIR}/gitspend-${STAMP}.db.gz"
trap 'rm -f "$TMP_BAK"' EXIT

sqlite3 "$DB_PATH" ".backup '${TMP_BAK}'"
gzip -c "$TMP_BAK" > "$OUT_GZ"
chmod 600 "$OUT_GZ"
rm -f "$TMP_BAK"

find "$BACKUP_DIR" -type f -name 'gitspend-*.db.gz' -mtime +"$RETENTION_DAYS" -delete

if [[ -n "$R2_REMOTE" ]] && command -v rclone >/dev/null 2>&1; then
  rclone copy "$OUT_GZ" "$R2_REMOTE" --quiet
fi

echo "backup complete: $OUT_GZ"
