#!/usr/bin/env bash
# =============================================================================
# PEMIRA 2026 - Verify a backup artifact without touching production
# =============================================================================
# Usage: ./verify-backup.sh <backup-file>
# Checks: file exists, checksum matches (if sidecar present), pg_restore can
# list the archive, and required election tables are present in the TOC.
# Set VERIFY_RESTORE_DB to an empty scratch database name to also perform a
# full restore (requires DATABASE_URL/admin PG* access).
#
# The production host has no PostgreSQL client packages installed, so the
# archive listing falls back to `docker exec ... pg_restore` inside the
# postgres container (override the name with POSTGRES_CONTAINER).
# =============================================================================
set -euo pipefail

BACKUP_FILE="${1:-}"
[ -n "$BACKUP_FILE" ] || { echo "usage: $0 <backup-file>"; exit 2; }
[ -f "$BACKUP_FILE" ] || { echo "ERROR: not found: $BACKUP_FILE"; exit 2; }

POSTGRES_CONTAINER="${POSTGRES_CONTAINER:-pemira_postgres}"

WORK_FILE="$BACKUP_FILE"
TMP_DECRYPT=""
TOC=""
# Must always return 0: an EXIT trap that ends on a failed test rewrites the
# script's exit status, which would report a good backup as a failed check.
cleanup() {
  [ -n "$TMP_DECRYPT" ] && rm -f "$TMP_DECRYPT"
  [ -n "$TOC" ] && rm -f "$TOC"
  return 0
}
trap cleanup EXIT

case "$BACKUP_FILE" in
  *.gpg)
    command -v gpg >/dev/null 2>&1 || { echo "ERROR: gpg required"; exit 1; }
    TMP_DECRYPT="$(mktemp)"
    gpg --batch --yes --output "$TMP_DECRYPT" --decrypt "$BACKUP_FILE"
    WORK_FILE="$TMP_DECRYPT"
    ;;
esac

sidecar_for() {
  case "$1" in
    *.gpg) printf '%s.sha256\n' "${1%.gpg}" ;;
    *)     printf '%s.sha256\n' "$1" ;;
  esac
}

SIDECAR="$(sidecar_for "$BACKUP_FILE")"
if [ -f "$SIDECAR" ]; then
  expected="$(cat "$SIDECAR")"
  actual="$(sha256sum "$WORK_FILE" | awk '{print $1}')"
  [ "$expected" = "$actual" ] || { echo "FAIL: checksum mismatch"; exit 1; }
  echo "PASS: checksum"
fi

# pg_restore on the host if available, otherwise inside the postgres container.
toc_list() { # $1 = output file
  if command -v pg_restore >/dev/null 2>&1; then
    pg_restore --list "$WORK_FILE" > "$1" 2>/dev/null
  else
    docker exec -i "$POSTGRES_CONTAINER" pg_restore --list < "$WORK_FILE" > "$1" 2>/dev/null
  fi
}

TOC="$(mktemp)"
toc_list "$TOC" || { echo "FAIL: unreadable archive"; exit 1; }
echo "PASS: archive readable"

for table in voters chairs candidate_groups ballots receipt_commitments election_configs audit_logs admin_users; do
  grep -q "TABLE DATA public ${table}" "$TOC" || { echo "FAIL: missing table data for ${table}"; exit 1; }
done
echo "PASS: required tables present"

if [ -n "${VERIFY_RESTORE_DB:-}" ]; then
  echo "Performing full restore into ${VERIFY_RESTORE_DB} ..."
  pg_restore --dbname="$VERIFY_RESTORE_DB" --clean --if-exists --no-owner --no-privileges \
    --single-transaction < "$WORK_FILE"
  psql "$VERIFY_RESTORE_DB" -v ON_ERROR_STOP=1 -c \
    "SELECT (SELECT count(*) FROM voters) AS voters, (SELECT count(*) FROM ballots) AS ballots;"
  echo "PASS: full restore"
fi

echo "Backup verification succeeded."
