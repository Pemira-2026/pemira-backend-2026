#!/usr/bin/env bash
# =============================================================================
# PEMIRA 2026 - Build, preflight, migrate, deploy, and smoke-test stack
# =============================================================================
# Run from the pemira-backend repository root:
#   ./deploy/scripts/deploy-stack.sh
#
# Optional environment overrides:
#   ENV_FILE=deploy/.env.production
#   FRONTEND_DIR=../pemira-frontend
#   ADMIN_DIR=../pemira-admin
#   API_PUBLIC_URL=https://api-pemira.pnj.ac.id/api/v1
#   TURNSTILE_SITE_KEY=<production-site-key>
#   SKIP_FRONTEND_BUILD=0|1
#   ENABLE_MONITORING=0|1
# =============================================================================
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT_DIR"

ENV_FILE="${ENV_FILE:-deploy/.env.production}"
COMPOSE_FILE="deploy/docker-compose.production.yml"
API_PUBLIC_URL="${API_PUBLIC_URL:-https://api-pemira.pnj.ac.id/api/v1}"
TURNSTILE_SITE_KEY="${TURNSTILE_SITE_KEY:-}"
SKIP_FRONTEND_BUILD="${SKIP_FRONTEND_BUILD:-0}"
ENABLE_MONITORING="${ENABLE_MONITORING:-0}"

[ -f "$ENV_FILE" ] || {
  echo "ERROR: $ENV_FILE not found. Run ./deploy/scripts/init-env.sh and fill remaining CHANGEME fields." >&2
  exit 1
}

env_val() { grep -E "^$1=" "$ENV_FILE" | head -1 | cut -d= -f2-; }

FRONTEND_DIST_PATH="$(env_val FRONTEND_DIST_PATH)"
ADMIN_DIST_PATH="$(env_val ADMIN_DIST_PATH)"
POSTGRES_USER="$(env_val POSTGRES_USER)"
POSTGRES_USER="${POSTGRES_USER:-pemira_app}"
POSTGRES_DB="$(env_val POSTGRES_DB)"
POSTGRES_DB="${POSTGRES_DB:-pemira_db}"
POSTGRES_PASSWORD="$(env_val POSTGRES_PASSWORD)"
METRICS_TOKEN="$(env_val METRICS_TOKEN)"

resolve_dir() {
  for candidate in "$@"; do
    if [ -n "$candidate" ] && [ -d "$candidate" ]; then
      (cd "$candidate" && pwd)
      return 0
    fi
  done
  return 1
}

if [ "$SKIP_FRONTEND_BUILD" != "1" ]; then
  echo "=== [1/6] Building voter & admin frontends ==="
  command -v npm >/dev/null 2>&1 || { echo "ERROR: npm not found (set SKIP_FRONTEND_BUILD=1 if dist/ is prebuilt)" >&2; exit 1; }

  FRONTEND_DIR="$(resolve_dir "${FRONTEND_DIR:-}" "../pemira-frontend" "../pemira-frontend-2026")" || {
    echo "ERROR: pemira-frontend directory not found. Set FRONTEND_DIR or SKIP_FRONTEND_BUILD=1." >&2
    exit 1
  }
  ADMIN_DIR="$(resolve_dir "${ADMIN_DIR:-}" "../pemira-admin" "../pemira-admin-2026")" || {
    echo "ERROR: pemira-admin directory not found. Set ADMIN_DIR or SKIP_FRONTEND_BUILD=1." >&2
    exit 1
  }

  if [ -z "$TURNSTILE_SITE_KEY" ] && [ -f "${FRONTEND_DIR}/.env.production" ]; then
    TURNSTILE_SITE_KEY="$(grep -E '^VITE_TURNSTILE_SITE_KEY=' "${FRONTEND_DIR}/.env.production" | head -1 | cut -d= -f2- || true)"
  fi
  if [ -z "$TURNSTILE_SITE_KEY" ] || printf '%s' "$TURNSTILE_SITE_KEY" | grep -q 'CHANGEME'; then
    echo "ERROR: Set TURNSTILE_SITE_KEY before building voter frontend." >&2
    exit 1
  fi

  mkdir -p "$FRONTEND_DIST_PATH" "$ADMIN_DIST_PATH"

  (
    cd "$FRONTEND_DIR"
    npm ci
    VITE_API_BASE_URL="$API_PUBLIC_URL" \
    VITE_TURNSTILE_SITE_KEY="$TURNSTILE_SITE_KEY" \
      npm run build
    find "$FRONTEND_DIST_PATH" -mindepth 1 -delete
    cp -a dist/. "${FRONTEND_DIST_PATH}/"
  )

  (
    cd "$ADMIN_DIR"
    npm ci
    VITE_API_BASE_URL="$API_PUBLIC_URL" \
      npm run build
    find "$ADMIN_DIST_PATH" -mindepth 1 -delete
    cp -a dist/. "${ADMIN_DIST_PATH}/"
  )
else
  echo "=== [1/6] Skipping frontend build (SKIP_FRONTEND_BUILD=1) ==="
fi

echo "=== [2/6] Running preflight gates ==="
./deploy/scripts/preflight.sh "$ENV_FILE"
./deploy/scripts/vps-preflight.sh "$ENV_FILE"

echo "=== [3/6] Validating Docker Compose config ==="
docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" config >/dev/null

echo "=== [4/6] Starting PostgreSQL & Redis and waiting for health ==="
docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" up -d postgres redis

wait_healthy() {
  local container="$1" tries=30
  for ((i = 1; i <= tries; i++)); do
    status="$(docker inspect -f '{{.State.Health.Status}}' "$container" 2>/dev/null || echo starting)"
    if [ "$status" = "healthy" ]; then
      echo "$container is healthy"
      return 0
    fi
    sleep 2
  done
  echo "ERROR: $container did not become healthy in time (status=$status)" >&2
  return 1
}

wait_healthy pemira_postgres
wait_healthy pemira_redis

echo "=== [5/6] Running SQL migrations ==="
POSTGRES_CONTAINER=pemira_postgres \
PGUSER="$POSTGRES_USER" \
PGDATABASE="$POSTGRES_DB" \
PGPASSWORD="$POSTGRES_PASSWORD" \
  ./deploy/scripts/migrate.sh

echo "=== [6/6] Starting API, Nginx, and running healthcheck ==="
compose_args=(-f "$COMPOSE_FILE" --env-file "$ENV_FILE")
if [ "$ENABLE_MONITORING" = "1" ]; then
  umask 077
  printf '%s' "$METRICS_TOKEN" > deploy/monitoring/pemira_metrics_token
  chmod 400 deploy/monitoring/pemira_metrics_token
  compose_args+=(--profile monitoring)
fi

docker compose "${compose_args[@]}" up -d --build
wait_healthy pemira_api
wait_healthy pemira_nginx

docker compose "${compose_args[@]}" ps

API_BASE="http://127.0.0.1:8081" \
HOST_HEADER="api-pemira.pnj.ac.id" \
METRICS_TOKEN="$METRICS_TOKEN" \
  ./deploy/scripts/healthcheck.sh

echo "Deploy complete. Release commit: $(git rev-parse HEAD)"
