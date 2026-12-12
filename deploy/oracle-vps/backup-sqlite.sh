#!/usr/bin/env bash
set -euo pipefail
umask 077

# Online SQLite backup script for gitspend-api (safe with WAL mode).
# See deploy/oracle-vps/BACKUP.md for full provisioning, migration, systemd timer,
# cron, and restore instructions.
#
# Install strictly under the unprivileged gitspend user (never root, so WAL/SHM
# ownership stays gitspend:gitspend). Recommended: systemd gitspend-backup.timer
# + gitspend-backup.service (User=gitspend, Group=gitspend, UMask=0077, journald).
# Alternative gitspend user crontab (logging inside the gitspend-owned backup dir):
#   0 3 * * * /usr/local/bin/backup-sqlite.sh >>/var/backups/gitspend-api/backup.log 2>&1

if [[ "$(id -u)" -eq 0 && "${ALLOW_ROOT_BACKUP:-0}" != "1" ]]; then
  echo "error: do not run backup-sqlite.sh as root (WAL/SHM ownership hazard); run as gitspend user" >&2
  exit 1
fi

CURRENT_USER="$(id -un)"
DB_PATH="${DB_PATH:-/var/lib/gitspend-api/gitspend.db}"
BACKUP_DIR="${BACKUP_DIR:-/var/backups/gitspend-api}"
RETENTION_DAYS="${RETENTION_DAYS:-14}"
R2_REMOTE="${R2_REMOTE:-}" # Optional rclone remote:bucket path, e.g. "r2:gitspend-backups"

if ! command -v sqlite3 >/dev/null 2>&1; then
  echo "error: sqlite3 CLI is required for online .backup snapshots" >&2
  exit 1
fi

if ! command -v gzip >/dev/null 2>&1; then
  echo "error: gzip is required to compress and verify backups" >&2
  exit 1
fi

if [[ ! "$RETENTION_DAYS" =~ ^[0-9]+$ ]]; then
  echo "error: RETENTION_DAYS must be a non-negative integer (got: $RETENTION_DAYS)" >&2
  exit 1
fi

if [[ ! -f "$DB_PATH" ]]; then
  echo "error: database not found at $DB_PATH" >&2
  exit 1
fi

if [[ ! -r "$DB_PATH" ]]; then
  echo "error: database is not readable by $CURRENT_USER: $DB_PATH (check ownership/permissions on $(dirname "$DB_PATH"))" >&2
  exit 1
fi

if [[ -e "${DB_PATH}-wal" && ! -r "${DB_PATH}-wal" ]]; then
  echo "error: WAL file is not readable by $CURRENT_USER: ${DB_PATH}-wal (fix ownership with chown gitspend:gitspend)" >&2
  exit 1
fi

if [[ -e "${DB_PATH}-shm" && ( ! -r "${DB_PATH}-shm" || ! -w "${DB_PATH}-shm" ) ]]; then
  echo "error: SHM file is not read/writable by $CURRENT_USER: ${DB_PATH}-shm (fix ownership with chown gitspend:gitspend)" >&2
  exit 1
fi

if [[ -e "$BACKUP_DIR" && ! -d "$BACKUP_DIR" ]]; then
  echo "error: BACKUP_DIR exists and is not a directory: $BACKUP_DIR" >&2
  exit 1
fi

if [[ ! -d "$BACKUP_DIR" ]]; then
  if ! mkdir -p "$BACKUP_DIR" 2>/dev/null; then
    echo "error: cannot create BACKUP_DIR $BACKUP_DIR as $CURRENT_USER; provision as root: install -d -o gitspend -g gitspend -m 0700 $BACKUP_DIR" >&2
    exit 1
  fi
fi

if [[ ! -w "$BACKUP_DIR" || ! -x "$BACKUP_DIR" ]]; then
  echo "error: BACKUP_DIR is not writable by $CURRENT_USER: $BACKUP_DIR (fix as root: chown -R gitspend:gitspend $BACKUP_DIR && chmod 0700 $BACKUP_DIR)" >&2
  exit 1
fi

if [[ "$(id -u)" -ne 0 && ! -O "$BACKUP_DIR" ]]; then
  echo "error: BACKUP_DIR $BACKUP_DIR is not owned by $CURRENT_USER (fix as root: chown -R gitspend:gitspend $BACKUP_DIR && chmod 0700 $BACKUP_DIR)" >&2
  exit 1
fi

if ! chmod 700 "$BACKUP_DIR"; then
  echo "error: failed to enforce mode 0700 on BACKUP_DIR: $BACKUP_DIR" >&2
  exit 1
fi

if [[ "$BACKUP_DIR" == *"'"* ]]; then
  echo "error: BACKUP_DIR must not contain single quotes: $BACKUP_DIR" >&2
  exit 1
fi

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
TMP_BAK="$(mktemp "${BACKUP_DIR}/gitspend-${STAMP}.XXXXXX.db")"
TMP_GZ="$(mktemp "${BACKUP_DIR}/gitspend-${STAMP}.XXXXXX.db.gz")"
OUT_GZ="${BACKUP_DIR}/gitspend-${STAMP}.db.gz"
trap 'rm -f "$TMP_BAK" "$TMP_GZ"' EXIT

sqlite3 -batch "$DB_PATH" ".timeout 5000" ".backup '${TMP_BAK}'"

QUICK_CHECK="$(sqlite3 -batch -noheader -list "$TMP_BAK" "PRAGMA quick_check;" | tr -d '\r\n')"
if [[ "${QUICK_CHECK,,}" != "ok" ]]; then
  echo "error: backup integrity check failed: $QUICK_CHECK" >&2
  exit 1
fi

gzip -c "$TMP_BAK" > "$TMP_GZ"
chmod 600 "$TMP_GZ"
mv -f "$TMP_GZ" "$OUT_GZ"

if ! gzip -t "$OUT_GZ"; then
  rm -f "$OUT_GZ"
  echo "error: compressed backup verification failed (gzip -t): $OUT_GZ" >&2
  exit 1
fi

rm -f "$TMP_BAK"

find "$BACKUP_DIR" -maxdepth 1 -type f -name 'gitspend-*.db.gz' -mtime +"$RETENTION_DAYS" -delete

if [[ -n "$R2_REMOTE" ]]; then
  if ! command -v rclone >/dev/null 2>&1; then
    echo "error: R2_REMOTE is set but rclone is not installed" >&2
    exit 1
  fi
  rclone copy "$OUT_GZ" "$R2_REMOTE" --quiet
fi

echo "backup complete: $OUT_GZ"
