#!/usr/bin/env bash
# Membuat akun admin/panitia pada database dev SQLite lokal.
#
# Berguna untuk menguji panel admin (pemira-admin) tanpa menyentuh database
# production. Password default HANYA untuk development.
#
# pemakaian:
#   bash scripts/dev-local-admin.sh                        # user: kpu.dev / pw: DevPanelKPU2026!
#   bash scripts/dev-local-admin.sh -username bebas -password "RahasiaKuat123!"

set -euo pipefail

cd "$(dirname "$0")/.."

USERNAME="kpu.dev"
PASSWORD="DevPanelKPU2026!"

while [[ $# -gt 0 ]]; do
  case "$1" in
    -username) USERNAME="$2"; shift 2 ;;
    -password) PASSWORD="$2"; shift 2 ;;
    *) echo "Argumen tidak dikenal: $1" >&2; exit 2 ;;
  esac
done

export DATABASE_URL=""
export DB_DRIVER="sqlite"
export DB_NAME="./pemira_dev.db"
export SERVER_ENV="development"

exec go run ./cmd/admin-user \
  -username "$USERNAME" \
  -email "$USERNAME@pnj.ac.id" \
  -name "Petugas KPU (Dev)" \
  -role kpu \
  -password "$PASSWORD"
