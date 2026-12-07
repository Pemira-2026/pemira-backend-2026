#!/usr/bin/env bash
# Menjalankan API backend secara lokal dengan SQLite (tanpa Postgres/Redis).
#
# Dipakai untuk pengujian frontend <-> backend di laptop:
#   - pemira-frontend  : http://localhost:5173
#   - pemira-admin     : http://localhost:5174
#   - backend API      : http://localhost:8080/api/v1
#
# PENTING:
#   - Ini HANYA untuk development. Jangan pakai di production.
#   - Database dev ada di ./pemira_dev.db (sudah masuk .gitignore).
#   - Redis tidak dijalankan; rate limiter & OAuth state memakai fallback
#     in-process/HMAC (status /health akan melaporkan "degraded").
#
# pemakaian:
#   bash scripts/dev-local-api.sh            # jalankan server
#   bash scripts/dev-local-api.sh --reset    # hapus DB dev lalu jalankan ulang

set -euo pipefail

cd "$(dirname "$0")/.."

if [[ "${1:-}" == "--reset" ]]; then
  echo "[dev-local] Menghapus database dev lama..."
  rm -f pemira_dev.db pemira_dev.db-journal pemira_dev.db-wal pemira_dev.db-shm
fi

export DATABASE_URL=""
export DB_DRIVER="sqlite"
export DB_NAME="./pemira_dev.db"
export SERVER_ENV="development"
export CAMPUS_EMAIL_DOMAIN="${CAMPUS_EMAIL_DOMAIN:-stu.pnj.ac.id}"
export VOTER_FRONTEND_URL="${VOTER_FRONTEND_URL:-http://localhost:5173}"
export ADMIN_FRONTEND_URL="${ADMIN_FRONTEND_URL:-http://localhost:5174}"

echo "[dev-local] Menjalankan API di http://localhost:8080 (SQLite: ${DB_NAME})"
exec go run ./cmd/api
