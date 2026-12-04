#!/usr/bin/env bash
set -euo pipefail

# Safe database restore helper for NEVERBE backups created by neverbe-db-backup.sh
# Usage:
#   neverbe-db-restore.sh <local-archive-or-r2-key> [--target-db <db_name>] [--yes]
# Examples:
#   neverbe-db-restore.sh /var/backups/neverbe/neverbe_2026-12-04_170000Z.sql.zst --target-db neverbe_restore_test --yes
#   neverbe-db-restore.sh daily/neverbe_2026-12-04_170000Z.sql.zst --target-db neverbe_restore_test --yes

if [ $# -lt 1 ]; then
  echo "Usage: $0 <local-path-or-r2-subpath> [--target-db <db>] [--yes]" >&2
  exit 2
fi

SOURCE="$1"
shift

ENV_FILE="${BACKUP_ENV_FILE:-/etc/neverbe/backup.env}"
if [ -f "${ENV_FILE}" ]; then
  set -a
  # shellcheck disable=SC1090
  source "${ENV_FILE}"
  set +a
fi

TARGET_DB="${DB_NAME:-neverbe}"
AUTO_YES=0

while [ $# -gt 0 ]; do
  case "$1" in
    --target-db)
      TARGET_DB="$2"
      shift 2
      ;;
    --yes)
      AUTO_YES=1
      shift
      ;;
    *)
      echo "Unknown flag: $1" >&2
      exit 2
      ;;
  esac
done

WORK_DIR="$(mktemp -d /tmp/neverbe-restore.XXXXXX)"
trap 'rm -rf "${WORK_DIR}"' EXIT

LOCAL_FILE="${SOURCE}"
if [ ! -f "${LOCAL_FILE}" ]; then
  command -v rclone >/dev/null 2>&1 || { echo "rclone required to fetch remote backup" >&2; exit 1; }
  BACKUP_R2_PREFIX="${BACKUP_R2_PREFIX:-neverbe}"
  BACKUP_R2_PREFIX="${BACKUP_R2_PREFIX#/}"
  BACKUP_R2_PREFIX="${BACKUP_R2_PREFIX%/}"

  export RCLONE_CONFIG=/dev/null
  export RCLONE_CONFIG_R2BACKUP_TYPE="s3"
  export RCLONE_CONFIG_R2BACKUP_PROVIDER="Cloudflare"
  export RCLONE_CONFIG_R2BACKUP_ACCESS_KEY_ID="${BACKUP_R2_ACCESS_KEY_ID:?Missing BACKUP_R2_ACCESS_KEY_ID}"
  export RCLONE_CONFIG_R2BACKUP_SECRET_ACCESS_KEY="${BACKUP_R2_SECRET_ACCESS_KEY:?Missing BACKUP_R2_SECRET_ACCESS_KEY}"
  export RCLONE_CONFIG_R2BACKUP_ENDPOINT="https://${BACKUP_R2_ACCOUNT_ID:?Missing BACKUP_R2_ACCOUNT_ID}.r2.cloudflarestorage.com"
  export RCLONE_CONFIG_R2BACKUP_NO_CHECK_BUCKET="true"
  export RCLONE_CONFIG_R2BACKUP_NO_HEAD="true"

  REMOTE_PATH="r2backup:${BACKUP_R2_BUCKET:-backups}/${BACKUP_R2_PREFIX}/${SOURCE#/}"
  LOCAL_FILE="${WORK_DIR}/$(basename "${SOURCE}")"
  echo "Downloading ${REMOTE_PATH}..."
  rclone copyto "${REMOTE_PATH}" "${LOCAL_FILE}"
  rclone copyto "${REMOTE_PATH}.sha256" "${LOCAL_FILE}.sha256" 2>/dev/null || true
fi

if [ -f "${LOCAL_FILE}.sha256" ]; then
  echo "Verifying SHA-256 checksum..."
  (cd "$(dirname "${LOCAL_FILE}")" && sha256sum -c "$(basename "${LOCAL_FILE}.sha256")")
fi

ZST_INPUT="${LOCAL_FILE}"
if [[ "${LOCAL_FILE}" == *.enc ]]; then
  : "${BACKUP_ENCRYPTION_PASSPHRASE:?Set BACKUP_ENCRYPTION_PASSPHRASE to decrypt .enc archive}"
  ZST_INPUT="${WORK_DIR}/decrypted.sql.zst"
  export BACKUP_ENCRYPTION_PASSPHRASE
  openssl enc -d -aes-256-cbc -pbkdf2 -iter 100000 \
    -in "${LOCAL_FILE}" -out "${ZST_INPUT}" -pass env:BACKUP_ENCRYPTION_PASSPHRASE
fi

zstd -t "${ZST_INPUT}"

if [ "${AUTO_YES}" -ne 1 ]; then
  read -r -p "Restore ${LOCAL_FILE} into MariaDB database '${TARGET_DB}'? [yes/NO] " confirm
  [ "${confirm}" = "yes" ] || { echo "Aborted."; exit 1; }
fi

mariadb -e "CREATE DATABASE IF NOT EXISTS \`${TARGET_DB}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"
zstd -dc "${ZST_INPUT}" | mariadb --default-character-set=utf8mb4 "${TARGET_DB}"
echo "Restore into '${TARGET_DB}' completed successfully."
