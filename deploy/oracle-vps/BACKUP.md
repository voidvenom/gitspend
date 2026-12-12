# Non-Root SQLite Backup & Restore Runbook (`gitspend-api`)

`gitspend-api` stores license, activation, webhook, and waitlist records in a WAL-mode SQLite database at `/var/lib/gitspend-api/gitspend.db` under the unprivileged `gitspend:gitspend` account.

[`backup-sqlite.sh`](backup-sqlite.sh) refuses to run as `root` by default (`ALLOW_ROOT_BACKUP=1` is an emergency override only). Running SQLite against a WAL database as `root` can create or rewrite `gitspend.db-wal` / `gitspend.db-shm` with `root:root` ownership, breaking `gitspend-api` writes after restart or checkpoint.

---

## 1. One-Time Root Provisioning (Fresh Host)

Run these commands once as `root` (or via `sudo`):

```bash
# Ensure the unprivileged service user exists
id -u gitspend >/dev/null 2>&1 || sudo useradd --system --home-dir /var/lib/gitspend-api --shell /usr/sbin/nologin gitspend

# Pre-create state and backup directories owned by gitspend:gitspend with mode 0700
sudo install -d -o gitspend -g gitspend -m 0700 /var/lib/gitspend-api /var/backups/gitspend-api

# Install backup script executable by gitspend, writable only by root
sudo install -o root -g root -m 0755 deploy/oracle-vps/backup-sqlite.sh /usr/local/bin/backup-sqlite.sh
```

Ensure `sqlite3` and `gzip` are installed (`sudo apt-get install -y sqlite3 gzip` on Ubuntu/Debian).

---

## 2. Migrating an Existing Host from Root Cron

If an existing VPS previously ran `/usr/local/bin/backup-sqlite.sh` from `/etc/cron.d/gitspend-backup` or root's crontab (and logged to `/var/log/gitspend-backup.log`), transition cleanly as `root`:

```bash
# 1. Remove any legacy root cron entries and root-owned log file
sudo rm -f /etc/cron.d/gitspend-backup
sudo crontab -l 2>/dev/null | grep -v 'backup-sqlite.sh' | sudo crontab - || true
sudo rm -f /var/log/gitspend-backup.log

# 2. Stop gitspend-api briefly to guarantee clean ownership across .db, -wal, and -shm
sudo systemctl stop gitspend-api

# 3. Provision/enforce directory ownership and mode 0700
sudo install -d -o gitspend -g gitspend -m 0700 /var/lib/gitspend-api /var/backups/gitspend-api
sudo chown -R gitspend:gitspend /var/lib/gitspend-api /var/backups/gitspend-api

# 4. Enforce 0600 on database files and existing backups
sudo find /var/lib/gitspend-api -maxdepth 1 -type f -exec chmod 0600 {} +
sudo find /var/backups/gitspend-api -maxdepth 1 -type f -exec chmod 0600 {} +

# 5. Update the installed backup script
sudo install -o root -g root -m 0755 deploy/oracle-vps/backup-sqlite.sh /usr/local/bin/backup-sqlite.sh

# 6. Restart gitspend-api and confirm zero root-owned files remain
sudo systemctl start gitspend-api
sudo ls -la /var/lib/gitspend-api /var/backups/gitspend-api
```

---

## 3. Scheduling Backups (Choose One)

### Option A (Recommended): Hardened Systemd Service + Timer

Using systemd logs directly to `journald` (no root `/var/log` permission issues, automatic log rotation, and `UMask=0077` / `ProtectSystem=strict` sandboxing). Ready-to-install unit files are checked into [`gitspend-backup.service`](gitspend-backup.service) and [`gitspend-backup.timer`](gitspend-backup.timer).

#### `gitspend-backup.service`

```ini
[Unit]
Description=Online SQLite backup for gitspend-api
After=local-fs.target network-online.target

[Service]
Type=oneshot
User=gitspend
Group=gitspend
UMask=0077
ExecStart=/usr/local/bin/backup-sqlite.sh
EnvironmentFile=-/etc/gitspend-api/backup.env
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
# SQLite WAL readers must be able to open/update the -shm sidecar in /var/lib/gitspend-api.
ReadWritePaths=/var/lib/gitspend-api /var/backups/gitspend-api
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
StandardOutput=journal
StandardError=journal
```

#### `gitspend-backup.timer`

```ini
[Unit]
Description=Daily online SQLite backup timer for gitspend-api

[Timer]
OnCalendar=*-*-* 03:00:00 UTC
RandomizedDelaySec=15m
Persistent=true
Unit=gitspend-backup.service

[Install]
WantedBy=timers.target
```

#### Install, Enable, and Smoke-Test

```bash
sudo install -o root -g root -m 0644 deploy/oracle-vps/gitspend-backup.service /etc/systemd/system/gitspend-backup.service
sudo install -o root -g root -m 0644 deploy/oracle-vps/gitspend-backup.timer /etc/systemd/system/gitspend-backup.timer
sudo systemctl daemon-reload
sudo systemctl enable --now gitspend-backup.timer

# Trigger an immediate test run and inspect journal output
sudo systemctl start gitspend-backup.service
sudo journalctl -u gitspend-backup.service -n 20 --no-pager
sudo systemctl list-timers gitspend-backup.timer --no-pager
```

> **Optional Cloudflare R2 (`rclone`) offload:** Put `R2_REMOTE=r2:gitspend-backups` and `RETENTION_DAYS=14` in `/etc/gitspend-api/backup.env` (`chmod 0600`, `root:root` — systemd loads `EnvironmentFile` before dropping privileges). Because `ProtectHome=true` blocks `~/.config/rclone/rclone.conf`, place the `rclone` config at `/etc/gitspend-api/rclone.conf` (`chown gitspend:gitspend`, `chmod 0600`) and set `RCLONE_CONFIG=/etc/gitspend-api/rclone.conf` in `/etc/gitspend-api/backup.env` (and add `ReadOnlyPaths=/etc/gitspend-api/rclone.conf` if needed).

### Option B: Unprivileged `gitspend` User Crontab

Do **not** redirect cron output to `/var/log/gitspend-backup.log` — the unprivileged `gitspend` user cannot create files in root-owned `/var/log`. Log inside `/var/backups/gitspend-api/backup.log` (which is inside the `0700` `gitspend:gitspend` backup directory):

```bash
sudo -u gitspend crontab -e
```

Add:

```cron
0 3 * * * /usr/local/bin/backup-sqlite.sh >>/var/backups/gitspend-api/backup.log 2>&1
```

Test manually as `gitspend`:

```bash
sudo -u gitspend /usr/local/bin/backup-sqlite.sh >>/var/backups/gitspend-api/backup.log 2>&1
sudo tail -n 10 /var/backups/gitspend-api/backup.log
sudo ls -la /var/backups/gitspend-api
```

---

## 4. What `backup-sqlite.sh` Verifies on Every Run

1. Refuses to execute as `root` unless `ALLOW_ROOT_BACKUP=1` is explicitly set.
2. Verifies `DB_PATH` exists and is readable by the running user, and that existing `-wal`/`-shm` sidecars are accessible.
3. Verifies `BACKUP_DIR` exists, is owned by the running non-root user, is writable, and has mode `0700`.
4. Uses `sqlite3 "$DB_PATH" ".timeout 5000" ".backup ..."` to capture a consistent WAL-safe online snapshot without locking out readers.
5. Runs `PRAGMA quick_check;` on the snapshot and aborts loudly if the result is not `ok`.
6. Compresses into a `0600` temp file inside `BACKUP_DIR`, atomically renames to `gitspend-<UTCSTAMP>.db.gz`, and verifies archive integrity with `gzip -t "$OUT_GZ"` before pruning older backups or uploading to `R2_REMOTE`.

---

## 5. Restore & Verification Runbook

Always verify the backup archive and decompressed SQLite file **before** stopping `gitspend-api` or replacing production state.

```bash
# 1. Choose the backup archive to restore
BACKUP_GZ="/var/backups/gitspend-api/gitspend-YYYYMMDDTHHMMSSZ.db.gz"

# 2. Verify gzip archive integrity
sudo gzip -t "$BACKUP_GZ"

# 3. Decompress into a staged file on the same filesystem as /var/lib/gitspend-api (for atomic mv)
STAGE_DB="/var/lib/gitspend-api/gitspend.db.restore.$$"
sudo bash -c 'umask 077 && gzip -dc "$1" > "$2"' _ "$BACKUP_GZ" "$STAGE_DB"
sudo chmod 0600 "$STAGE_DB"

# 4. Run full SQLite integrity_check (must print exactly: ok) and sanity-check table counts
sudo sqlite3 "$STAGE_DB" "PRAGMA integrity_check;"
sudo sqlite3 "$STAGE_DB" "SELECT 'licenses', count(*) FROM licenses UNION ALL SELECT 'activations', count(*) FROM activations UNION ALL SELECT 'waitlist', count(*) FROM waitlist;"

# 5. Stop gitspend-api (and stop any running backup job)
sudo systemctl stop gitspend-api gitspend-backup.service

# 6. Optional: preserve a safety copy of the current DB before overwriting
PRE_RESTORE="/var/backups/gitspend-api/pre-restore-$(date -u +%Y%m%dT%H%M%SZ).db"
sudo cp -a /var/lib/gitspend-api/gitspend.db "$PRE_RESTORE"
sudo chown gitspend:gitspend "$PRE_RESTORE"
sudo chmod 0600 "$PRE_RESTORE"

# 7. Set gitspend ownership & 0600 mode, remove stale WAL/SHM files, and atomically replace DB
sudo chown gitspend:gitspend "$STAGE_DB"
sudo chmod 0600 "$STAGE_DB"
sudo rm -f /var/lib/gitspend-api/gitspend.db-wal /var/lib/gitspend-api/gitspend.db-shm
sudo mv -f "$STAGE_DB" /var/lib/gitspend-api/gitspend.db

# 8. Restart gitspend-api and verify health & file ownership
sudo systemctl start gitspend-api
sudo systemctl status gitspend-api --no-pager
curl -fsS http://127.0.0.1:8780/healthz
sudo ls -la /var/lib/gitspend-api
```

> **Critical:** Always delete stale `gitspend.db-wal` and `gitspend.db-shm` files while `gitspend-api` is stopped before starting the service against the restored database; otherwise SQLite will replay old WAL frames onto the restored DB file.
