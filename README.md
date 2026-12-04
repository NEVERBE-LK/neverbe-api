# server

High-performance Go API server built with **Gin**, **MySQL/MariaDB**, and **Cloudflare R2**.

## Environments (`testing` & `production`)

- **Testing (local default):** `.env.testing`
  - Local MySQL `8.4` database: `neverbe_testing` (47-table schema synced from production data)
  - Dedicated Cloudflare R2 testing bucket: `neverbe-object-storage-testing` (`https://test-storage.neverbe.lk`)
- **Production (`5.222.49.34`):** `.env.production`
  - MariaDB `11.8` database: `neverbe`
  - Cloudflare R2 bucket: `neverbe-object-storage` (`https://storage.neverbe.lk`)

## Local Development

```bash
# Hot-reload server on :8080 using .env.testing
make dev

# Or run without hot-reload
make run-testing
```

Check API liveness and readiness. `/livez` checks that the process responds.
`/health` and `/api/v1/health` also check MySQL when configured and return HTTP
503 if it is unavailable.

```bash
curl -fsS http://localhost:8080/livez
curl -fsS http://localhost:8080/health
```

## Testing & Database Commands

```bash
# Unit tests only
make test

# Unit + MySQL integration tests (against neverbe_testing)
make test-int

# Refresh local neverbe_testing data from production (ssh neverbe)
make db-sync
```

## Build & Deploy to Hetzner (`5.222.49.34`)

```bash
make build-linux
scp bin/server neverbe:/usr/local/bin/api-server
```

## CI/CD (GitHub Actions → Hetzner Blue/Green)

- Workflow: [`.github/workflows/ci-deploy.yml`](.github/workflows/ci-deploy.yml) runs `go vet`, MariaDB `11.8` integration tests (`go test -race -count=1 ./...`), builds the static Linux binary, and performs a zero-downtime Blue/Green deploy on `main` pushes (`blue` `127.0.0.1:8081` <-> `green` `127.0.0.1:8082`).
- Health Monitor: [`.github/workflows/health-monitor.yml`](.github/workflows/health-monitor.yml) checks `https://api.neverbe.lk/health` every 15 minutes.
- Systemd & Caddy Switcher: [`deploy/neverbe-api@.service`](deploy/neverbe-api@.service) (loads `/etc/neverbe/api.env` with `BIND_ADDR=127.0.0.1` + `/etc/neverbe/slot-%i.env`) and [`deploy/neverbe-switch-upstream.sh`](deploy/neverbe-switch-upstream.sh) (`/usr/local/bin/neverbe-switch-upstream`).
- Required GitHub `production` environment secrets: `HETZNER_HOST`, `HETZNER_USER`, `HETZNER_SSH_KEY`, `HETZNER_KNOWN_HOSTS`.

### Production Operations Runbook (`ssh neverbe`)

```bash
# Active upstream & slot status
ssh neverbe "cat /etc/caddy/api-upstream.caddy && systemctl status neverbe-api@blue neverbe-api@green --no-pager"
ssh neverbe "journalctl -u neverbe-api@blue -u neverbe-api@green -n 50 --no-pager"

# Update/rotate runtime secrets (kept outside Git at /etc/neverbe/api.env)
# Edit /etc/neverbe/api.env on Hetzner directly, then re-run CI deploy or restart active slot

# Manual rollback to a previous release in /opt/neverbe/releases/ onto inactive slot
ssh neverbe "ls -1dt /opt/neverbe/releases/*"
ssh neverbe "ln -sfn /opt/neverbe/releases/<release-sha> /opt/neverbe/slots/blue && systemctl restart neverbe-api@blue && /usr/local/bin/neverbe-switch-upstream 8081"
```

## Automated Database Backups (Hetzner MariaDB → R2 `backups/neverbe/`)

- **Scripts & Units:** [`deploy/neverbe-db-backup.sh`](deploy/neverbe-db-backup.sh) (`/usr/local/bin/neverbe-db-backup`), [`deploy/neverbe-db-restore.sh`](deploy/neverbe-db-restore.sh) (`/usr/local/bin/neverbe-db-restore`), [`deploy/neverbe-db-backup.service`](deploy/neverbe-db-backup.service), [`deploy/neverbe-db-backup.timer`](deploy/neverbe-db-backup.timer).
- **Schedule:** Daily at `02:15 Asia/Colombo` (`20:45 UTC`) via `neverbe-db-backup.timer` (`Persistent=true`). The service uses `Restart=no` and `TimeoutStartSec=10min` so failed/stalled runs never loop. Timestamps, `_IST` filenames, and Sunday/1st-of-month checks all use `Asia/Colombo`.
- **R2-Only Fail-Safe Flow:**
  1. Acquires `flock` lock and dumps `neverbe` (`--single-transaction --quick --routines --triggers --events`) into an ephemeral `/tmp/neverbe-db-backup.*` directory (always wiped on exit/error — zero persistent backup storage on the VPS).
  2. Verifies raw SQL header/trailer (`-- Dump completed`), compresses with `zstd -T0 -9`, verifies `zstd -t`, and computes `.sha256` (optional AES-256 encryption if `BACKUP_ENCRYPTION_PASSPHRASE` is set in `/etc/neverbe/backup.env`).
  3. Uploads directly to Cloudflare R2 `backups:neverbe/daily/` via `rclone` with bounded retries/timeouts, verifies exact remote byte size BEFORE uploading `.sha256` or deleting anything old, and promotes server-side copies to `weekly/` (Sundays) and `monthly/` (1st of month).
  4. **Auto-cleanup & email notifications:** keeps the newest **`7` daily**, **`4` weekly**, and **`6` monthly** archives (+ matching `.sha256`) on R2, and sends Mailtrap status emails on both success (`[OK]`) and failure (`[ALERT]`) when `BACKUP_ALERT_EMAIL` is set in `/etc/neverbe/backup.env`.

```bash
# Run a backup manually
ssh neverbe "/usr/local/bin/neverbe-db-backup"

# Check backup logs & timer
ssh neverbe "systemctl list-timers neverbe-db-backup.timer && journalctl -u neverbe-db-backup -n 30 --no-pager"

# Restore drill into a test database
ssh neverbe "/usr/local/bin/neverbe-db-restore daily/<archive>.sql.zst --target-db neverbe_restore_test"
```

> Keep [`migrations/001_initial_schema.sql`](migrations/001_initial_schema.sql) and integration tests self-contained so CI passes on a fresh empty `mariadb:11.8` container.
