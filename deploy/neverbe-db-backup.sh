#!/usr/bin/env bash
set -euo pipefail
umask 077

# Production MariaDB backup -> Cloudflare R2 only (ephemeral /tmp staging, zero local retention)
# Safety guarantees:
# - Non-blocking flock prevents overlapping runs or retry loops
# - Bounded timeouts on dump and R2 transfer prevent stuck processes
# - Integrity checks (zstd -t + header/trailer + non-empty) run BEFORE upload
# - Remote upload byte-size verified BEFORE rotating/deleting any old R2 backups
# - Cleanup trap always deletes ephemeral staging files even on error/interrupt

ENV_FILE="${BACKUP_ENV_FILE:-/etc/neverbe/backup.env}"
LOCK_FILE="${BACKUP_LOCK_FILE:-/run/neverbe-db-backup.lock}"

if [ -f "${ENV_FILE}" ]; then
  set -a
  # shellcheck disable=SC1090
  source "${ENV_FILE}"
  set +a
fi

DB_NAME="${DB_NAME:-neverbe}"
MYSQL_DEFAULTS_FILE="${MYSQL_DEFAULTS_FILE:-/etc/neverbe/backup.my.cnf}"
DUMP_TIMEOUT_SEC="${DUMP_TIMEOUT_SEC:-300}"
BACKUP_TZ="${BACKUP_TZ:-Asia/Colombo}"
export TZ="${BACKUP_TZ}"

BACKUP_R2_ACCOUNT_ID="${BACKUP_R2_ACCOUNT_ID:-}"
BACKUP_R2_BUCKET="${BACKUP_R2_BUCKET:-backups}"
BACKUP_R2_PREFIX="${BACKUP_R2_PREFIX:-neverbe}"
BACKUP_R2_PREFIX="${BACKUP_R2_PREFIX#/}"
BACKUP_R2_PREFIX="${BACKUP_R2_PREFIX%/}"
BACKUP_R2_ACCESS_KEY_ID="${BACKUP_R2_ACCESS_KEY_ID:-}"
BACKUP_R2_SECRET_ACCESS_KEY="${BACKUP_R2_SECRET_ACCESS_KEY:-}"

# Count-based GFS retention on R2 (keeps newest N per tier, deletes older ones after upload verification)
DAILY_KEEP_COUNT="${DAILY_KEEP_COUNT:-7}"
WEEKLY_KEEP_COUNT="${WEEKLY_KEEP_COUNT:-4}"
MONTHLY_KEEP_COUNT="${MONTHLY_KEEP_COUNT:-6}"

BACKUP_ENCRYPTION_PASSPHRASE="${BACKUP_ENCRYPTION_PASSPHRASE:-}"
BACKUP_ALERT_EMAIL="${BACKUP_ALERT_EMAIL:-}"
BACKUP_NOTIFY_ON_SUCCESS="${BACKUP_NOTIFY_ON_SUCCESS:-true}"

log() {
  printf '%s [%s] %s\n' "$(date +'%Y-%m-%dT%H:%M:%S%z')" "$1" "$2"
}

send_mail_notification() {
  local subject="$1"
  local body_text="$2"
  local mail_key="${MAILTRAP_API_KEY:-}"
  local mail_from="${MAIL_FROM:-orders@neverbe.lk}"

  [ -n "${BACKUP_ALERT_EMAIL}" ] || return 0
  if [ -z "${mail_key}" ] && [ -f /etc/neverbe/api.env ]; then
    mail_key="$(grep -E '^(MAILTRAP_API_KEY|MAILTRAP_TOKEN)=' /etc/neverbe/api.env | head -n1 | cut -d= -f2- | tr -d "\"'\r" || true)"
  fi
  if [ -z "${mail_key}" ]; then
    log "WARN" "Mailtrap API key not found; skipping backup notification email."
    return 0
  fi

  local payload resp http_code
  payload="$(python3 -c 'import json, sys; print(json.dumps({
    "from": {"email": sys.argv[1], "name": "NEVERBE Backup Monitor"},
    "to": [{"email": sys.argv[2]}],
    "subject": sys.argv[3],
    "text": sys.argv[4]
  }))' "${mail_from}" "${BACKUP_ALERT_EMAIL}" "${subject}" "${body_text}" 2>/dev/null || true)"

  if [ -n "${payload}" ]; then
    resp="$(curl -sS --max-time 10 -w $'\n%{http_code}' -X POST "https://send.api.mailtrap.io/api/send" \
      -H "Authorization: Bearer ${mail_key}" \
      -H "Content-Type: application/json" \
      -d "${payload}" 2>&1 || true)"
    http_code="${resp##*$'\n'}"
    if [[ "${http_code}" =~ ^2[0-9][0-9]$ ]]; then
      log "INFO" "Notification email sent to ${BACKUP_ALERT_EMAIL} (HTTP ${http_code})"
    else
      log "WARN" "Backup notification email failed (HTTP ${http_code}): ${resp}"
    fi
  fi
}

send_failure_alert() {
  local exit_code="$1"
  local line_no="$2"
  local host
  host="$(hostname -f 2>/dev/null || hostname)"
  send_mail_notification \
    "[ALERT] DB backup failed on ${host}" \
    "MariaDB backup for database '${DB_NAME}' failed on ${host} at $(date +'%Y-%m-%d %H:%M:%S %Z') (exit=${exit_code}, line=${line_no}). Existing R2 backups were NOT modified. Check: journalctl -u neverbe-db-backup -n 50 --no-pager" || true
}

send_success_alert() {
  [ "${BACKUP_NOTIFY_ON_SUCCESS}" = "true" ] || return 0
  local host promo_summary
  host="$(hostname -f 2>/dev/null || hostname)"
  promo_summary="${PROMOTED_SUMMARY:-none}"
  send_mail_notification \
    "[OK] DB backup succeeded (${DB_NAME} @ ${TS_LOCAL})" \
    "MariaDB backup completed cleanly on ${host}.
Database: ${DB_NAME}
Time (IST): $(date +'%Y-%m-%d %H:%M:%S %Z')
Daily R2 Object: ${REMOTE_DAILY}
Verified Size: ${REMOTE_BYTES} bytes
Promotions: ${promo_summary}
Retention Keep Counts: daily=${DAILY_KEEP_COUNT}, weekly=${WEEKLY_KEEP_COUNT}, monthly=${MONTHLY_KEEP_COUNT}" || true
}

WORK_DIR=""
cleanup() {
  local rc=$?
  if [ -n "${WORK_DIR}" ] && [ -d "${WORK_DIR}" ]; then
    rm -rf "${WORK_DIR}"
  fi
  if [ "${rc}" -ne 0 ]; then
    log "ERROR" "Backup aborted safely with exit code ${rc}; staging cleaned and existing R2 backups left untouched"
  fi
}
on_error() {
  local rc=$?
  local line_no="$1"
  trap - ERR
  send_failure_alert "${rc}" "${line_no}"
  exit "${rc}"
}
trap 'on_error ${LINENO}' ERR
trap cleanup EXIT

# Prevent overlapping runs / loops
exec 9>"${LOCK_FILE}"
if ! flock -n 9; then
  log "ERROR" "Another backup process already holds ${LOCK_FILE}; exiting without looping."
  exit 1
fi

for cmd in mariadb-dump zstd sha256sum flock rclone timeout; do
  command -v "${cmd}" >/dev/null 2>&1 || {
    log "ERROR" "Missing required command: ${cmd}"
    exit 1
  }
done

if [ ! -f "${MYSQL_DEFAULTS_FILE}" ]; then
  log "ERROR" "MySQL defaults file not found: ${MYSQL_DEFAULTS_FILE}"
  exit 1
fi

if [ -z "${BACKUP_R2_ACCOUNT_ID}" ] || [ -z "${BACKUP_R2_ACCESS_KEY_ID}" ] || [ -z "${BACKUP_R2_SECRET_ACCESS_KEY}" ]; then
  log "ERROR" "Missing BACKUP_R2_ACCOUNT_ID, BACKUP_R2_ACCESS_KEY_ID, or BACKUP_R2_SECRET_ACCESS_KEY in ${ENV_FILE}"
  exit 1
fi

WORK_DIR="$(mktemp -d /tmp/neverbe-db-backup.XXXXXX)"

TS_LOCAL="$(date +'%Y-%m-%d_%H%M%S_IST')"
DATE_LOCAL="$(date +'%Y-%m-%d')"
MONTH_LOCAL="$(date +'%Y-%m')"
DOW_LOCAL="$(date +'%u')"
DOM_LOCAL="$(date +'%d')"

BASE_NAME="${DB_NAME}_${TS_LOCAL}"
RAW_SQL="${WORK_DIR}/${BASE_NAME}.sql"
ZST_FILE="${WORK_DIR}/${BASE_NAME}.sql.zst"

# 1. Bounded consistent InnoDB snapshot to ephemeral temp file (zero DB locks)
log "INFO" "Dumping '${DB_NAME}' into ephemeral staging..."
timeout --foreground "${DUMP_TIMEOUT_SEC}s" \
  mariadb-dump \
    --defaults-extra-file="${MYSQL_DEFAULTS_FILE}" \
    --single-transaction \
    --quick \
    --routines \
    --triggers \
    --events \
    --hex-blob \
    --default-character-set=utf8mb4 \
    --add-drop-table \
    "${DB_NAME}" > "${RAW_SQL}"

# Verify raw SQL dump is non-empty and structurally complete before compressing
[ -s "${RAW_SQL}" ] || { log "ERROR" "Raw SQL dump is empty"; exit 1; }
head -n 5 "${RAW_SQL}" | grep -E "MariaDB dump|MySQL dump" >/dev/null || { log "ERROR" "Dump header missing"; exit 1; }
tail -n 20 "${RAW_SQL}" | grep -F "Dump completed" >/dev/null || { log "ERROR" "Dump trailer 'Dump completed' missing"; exit 1; }

zstd -T0 -9 --quiet "${RAW_SQL}" -o "${ZST_FILE}"
rm -f "${RAW_SQL}"

# Verify compressed zstd archive integrity before upload
zstd -t --quiet "${ZST_FILE}"
[ -s "${ZST_FILE}" ] || { log "ERROR" "Compressed archive is empty"; exit 1; }

FINAL_FILE="${ZST_FILE}"
FINAL_NAME="${BASE_NAME}.sql.zst"
EXT="sql.zst"

if [ -n "${BACKUP_ENCRYPTION_PASSPHRASE}" ]; then
  command -v openssl >/dev/null 2>&1 || { log "ERROR" "openssl required for BACKUP_ENCRYPTION_PASSPHRASE"; exit 1; }
  export BACKUP_ENCRYPTION_PASSPHRASE
  openssl enc -aes-256-cbc -pbkdf2 -iter 100000 -salt \
    -in "${ZST_FILE}" -out "${ZST_FILE}.enc" -pass env:BACKUP_ENCRYPTION_PASSPHRASE
  rm -f "${ZST_FILE}"
  FINAL_FILE="${ZST_FILE}.enc"
  FINAL_NAME="${BASE_NAME}.sql.zst.enc"
  EXT="sql.zst.enc"
fi

SHA_FILE="${WORK_DIR}/${FINAL_NAME}.sha256"
(cd "${WORK_DIR}" && sha256sum "${FINAL_NAME}" > "${FINAL_NAME}.sha256")
ARCHIVE_BYTES="$(stat -c%s "${FINAL_FILE}")"
log "INFO" "Archive verified (${ARCHIVE_BYTES} bytes); uploading directly to R2"

# 2. Configure rclone in memory (zero config file on disk, zero noisy ?versionId HEAD 501)
export RCLONE_CONFIG=/dev/null
export RCLONE_CONFIG_R2BACKUP_TYPE="s3"
export RCLONE_CONFIG_R2BACKUP_PROVIDER="Cloudflare"
export RCLONE_CONFIG_R2BACKUP_ACCESS_KEY_ID="${BACKUP_R2_ACCESS_KEY_ID}"
export RCLONE_CONFIG_R2BACKUP_SECRET_ACCESS_KEY="${BACKUP_R2_SECRET_ACCESS_KEY}"
export RCLONE_CONFIG_R2BACKUP_ENDPOINT="https://${BACKUP_R2_ACCOUNT_ID}.r2.cloudflarestorage.com"
export RCLONE_CONFIG_R2BACKUP_ACL="private"
export RCLONE_CONFIG_R2BACKUP_NO_CHECK_BUCKET="true"
export RCLONE_CONFIG_R2BACKUP_NO_HEAD="true"

RCLONE_FLAGS=(--retries 3 --low-level-retries 3 --contimeout 15s --timeout 2m --no-update-modtime)
REMOTE_ROOT="r2backup:${BACKUP_R2_BUCKET}/${BACKUP_R2_PREFIX}"
REMOTE_DAILY="${REMOTE_ROOT}/daily/${FINAL_NAME}"
REMOTE_DAILY_SHA="${REMOTE_DAILY}.sha256"

# Upload archive FIRST; verify byte size BEFORE uploading checksum or pruning anything old
rclone copyto "${FINAL_FILE}" "${REMOTE_DAILY}" "${RCLONE_FLAGS[@]}"
REMOTE_BYTES="$(rclone lsf --format s "${REMOTE_DAILY}" 2>/dev/null | head -n1 || echo 0)"
if [ "${REMOTE_BYTES}" != "${ARCHIVE_BYTES}" ]; then
  log "ERROR" "Upload verification mismatch: local=${ARCHIVE_BYTES} remote=${REMOTE_BYTES}; cleaning incomplete remote object"
  rclone deletefile "${REMOTE_DAILY}" >/dev/null 2>&1 || true
  exit 1
fi

rclone copyto "${SHA_FILE}" "${REMOTE_DAILY_SHA}" "${RCLONE_FLAGS[@]}"
log "INFO" "Uploaded & verified: ${REMOTE_DAILY} (${REMOTE_BYTES} bytes)"

# 3. Server-side GFS promotions (Sunday -> weekly/, 1st of month -> monthly/ in Asia/Colombo time)
PROMOTED_SUMMARY=""
if [ "${DOW_LOCAL}" = "7" ] || [ "${FORCE_WEEKLY:-0}" = "1" ]; then
  REMOTE_WEEKLY="${REMOTE_ROOT}/weekly/${DB_NAME}_${DATE_LOCAL}.${EXT}"
  log "INFO" "Promoting weekly snapshot: ${REMOTE_WEEKLY}"
  rclone copyto "${REMOTE_DAILY}" "${REMOTE_WEEKLY}" "${RCLONE_FLAGS[@]}"
  rclone copyto "${REMOTE_DAILY_SHA}" "${REMOTE_WEEKLY}.sha256" "${RCLONE_FLAGS[@]}"
  PROMOTED_SUMMARY="${REMOTE_WEEKLY}"
fi

if [ "${DOM_LOCAL}" = "01" ] || [ "${FORCE_MONTHLY:-0}" = "1" ]; then
  REMOTE_MONTHLY="${REMOTE_ROOT}/monthly/${DB_NAME}_${MONTH_LOCAL}.${EXT}"
  log "INFO" "Promoting monthly snapshot: ${REMOTE_MONTHLY}"
  rclone copyto "${REMOTE_DAILY}" "${REMOTE_MONTHLY}" "${RCLONE_FLAGS[@]}"
  rclone copyto "${REMOTE_DAILY_SHA}" "${REMOTE_MONTHLY}.sha256" "${RCLONE_FLAGS[@]}"
  PROMOTED_SUMMARY="${PROMOTED_SUMMARY:+${PROMOTED_SUMMARY}, }${REMOTE_MONTHLY}"
fi

# 4. Safe count-based remote cleanup AFTER new backup is 100% verified
prune_remote_tier() {
  local tier="$1"
  local keep_count="$2"
  local tier_path="${REMOTE_ROOT}/${tier}"

  mapfile -t remote_archives < <(
    rclone lsf "${tier_path}/" --files-only 2>/dev/null \
      | grep -E "^${DB_NAME}_.*\.(sql\.zst|sql\.zst\.enc)$" \
      | sort -r || true
  )

  local total="${#remote_archives[@]}"
  if [ "${total}" -le "${keep_count}" ]; then
    log "INFO" "R2 ${tier}/ has ${total} backup(s) (limit ${keep_count}); nothing to remove"
    return 0
  fi

  for old_archive in "${remote_archives[@]:${keep_count}}"; do
    log "INFO" "Removing old R2 ${tier}/ backup: ${old_archive}"
    rclone deletefile "${tier_path}/${old_archive}" "${RCLONE_FLAGS[@]}" || true
    rclone deletefile "${tier_path}/${old_archive}.sha256" "${RCLONE_FLAGS[@]}" >/dev/null 2>&1 || true
  done
}

prune_remote_tier "daily" "${DAILY_KEEP_COUNT}"
prune_remote_tier "weekly" "${WEEKLY_KEEP_COUNT}"
prune_remote_tier "monthly" "${MONTHLY_KEEP_COUNT}"

log "INFO" "R2-only backup & retention cleanup completed cleanly."
send_success_alert
