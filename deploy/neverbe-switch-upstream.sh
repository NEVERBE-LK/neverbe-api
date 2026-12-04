#!/usr/bin/env bash
set -euo pipefail

# Safely switches Caddy's active API upstream between local blue (8081) and green (8082) slots.
PORT="${1:-}"
case "${PORT}" in
  8081)
    ACTIVE_SLOT="blue"
    INACTIVE_SLOT="green"
    ;;
  8082)
    ACTIVE_SLOT="green"
    INACTIVE_SLOT="blue"
    ;;
  *)
    echo "Usage: $0 <8081|8082>" >&2
    exit 2
    ;;
esac

UPSTREAM_FILE="/etc/caddy/api-upstream.caddy"
TMP_FILE="$(mktemp /etc/caddy/.api-upstream.XXXXXX)"
BACKUP_FILE=""
trap 'rm -f "${TMP_FILE}" "${BACKUP_FILE:-}"' EXIT

if [ -f "${UPSTREAM_FILE}" ]; then
  BACKUP_FILE="$(mktemp /etc/caddy/.api-upstream-bak.XXXXXX)"
  cp -a "${UPSTREAM_FILE}" "${BACKUP_FILE}"
fi

cat > "${TMP_FILE}" <<EOF
reverse_proxy 127.0.0.1:${PORT} {
	header_up X-Forwarded-For {client_ip}
}
EOF

chmod 0644 "${TMP_FILE}"
mv -f "${TMP_FILE}" "${UPSTREAM_FILE}"

if ! caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null; then
  echo "caddy validate failed; restoring previous upstream config" >&2
  if [ -n "${BACKUP_FILE}" ] && [ -f "${BACKUP_FILE}" ]; then
    mv -f "${BACKUP_FILE}" "${UPSTREAM_FILE}"
  fi
  exit 1
fi

systemctl reload caddy
systemctl enable "neverbe-api@${ACTIVE_SLOT}" >/dev/null 2>&1 || true
systemctl disable "neverbe-api@${INACTIVE_SLOT}" >/dev/null 2>&1 || true
