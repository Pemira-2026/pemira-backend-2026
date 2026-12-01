#!/usr/bin/env bash
# =============================================================================
# PEMIRA 2026 - Initialize deploy/.env.production with random internal secrets
# =============================================================================
# Generates URL-safe cryptographic secrets for Postgres, Redis, JWT, Receipt,
# and Metrics while leaving external/custody keys marked CHANGEME for manual
# entry (Google OAuth, Turnstile secret, KPU_MASTER_SECRET, BAWASLU_AUDIT_SECRET).
# Never overwrites an existing deploy/.env.production.
# =============================================================================
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
TEMPLATE="${ROOT_DIR}/.env.production.example"
TARGET="${1:-${ROOT_DIR}/deploy/.env.production}"

[ -f "$TEMPLATE" ] || { echo "ERROR: template not found: $TEMPLATE" >&2; exit 1; }
if [ -e "$TARGET" ]; then
  echo "ERROR: $TARGET already exists; refusing to overwrite." >&2
  exit 1
fi

command -v openssl >/dev/null 2>&1 || { echo "ERROR: openssl is required" >&2; exit 1; }

# Hex (64 chars) avoids '/', '+', '=' inside DATABASE_URL.
rand_hex() { openssl rand -hex 32; }
# URL-safe base64 (64 chars) for signing/HMAC/token secrets.
rand_b64url() { openssl rand -base64 48 | tr '+/' '-_' | tr -d '='; }

db_pass="$(rand_hex)"
redis_pass="$(rand_hex)"
jwt_secret="$(rand_b64url)"
receipt_key="$(rand_b64url)"
receipt_salt="$(rand_b64url)"
metrics_token="$(rand_b64url)"

umask 077
cp "$TEMPLATE" "$TARGET"
chmod 600 "$TARGET"

replace_kv() {
  local key="$1" val="$2"
  local escaped
  escaped="$(printf '%s' "$val" | sed 's/[&|\\]/\\&/g')"
  sed -i "s|^${key}=.*|${key}=${escaped}|" "$TARGET"
}

replace_kv "DATABASE_URL" "postgresql://pemira_app:${db_pass}@postgres:5432/pemira_db?sslmode=disable"
replace_kv "DB_PASSWORD" "$db_pass"
replace_kv "POSTGRES_PASSWORD" "$db_pass"
replace_kv "REDIS_PASSWORD" "$redis_pass"
replace_kv "JWT_SECRET" "$jwt_secret"
replace_kv "RECEIPT_SECRET_KEY" "$receipt_key"
replace_kv "RECEIPT_SALT" "$receipt_salt"
replace_kv "METRICS_TOKEN" "$metrics_token"

echo "Created $TARGET (mode 600) with generated DB/Redis/JWT/Receipt/Metrics secrets."
echo "Remaining CHANGEME fields you MUST fill manually before preflight:"
grep -E 'CHANGEME' "$TARGET" | cut -d= -f1 | sed 's/^/  - /'
