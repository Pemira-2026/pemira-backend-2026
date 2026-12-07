#!/usr/bin/env bash
# PEMIRA VPS handoff preflight. Does not print secret values.
set -uo pipefail

ENV_FILE="${1:-.env.production}"
ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
failures=0
fail() { echo "FAIL: $*"; failures=$((failures + 1)); }
pass() { echo "PASS: $*"; }
warn() { echo "WARN: $*"; }

[ -f "$ENV_FILE" ] || { echo "FAIL: env file not found: $ENV_FILE"; exit 1; }
perm="$(stat -c '%a' "$ENV_FILE" 2>/dev/null || echo unknown)"
[ "$perm" = 600 ] || fail "$ENV_FILE permissions are $perm; expected 600"

grep -v '^#' "$ENV_FILE" | grep -q 'CHANGEME' && fail "$ENV_FILE still contains CHANGEME"
for key in SERVER_ENV DATABASE_URL DB_DRIVER REDIS_HOST REDIS_PORT REDIS_PASSWORD JWT_SECRET RECEIPT_SECRET_KEY RECEIPT_SALT KPU_MASTER_SECRET BAWASLU_AUDIT_SECRET GOOGLE_CLIENT_ID GOOGLE_CLIENT_SECRET GOOGLE_REDIRECT_URL CAMPUS_EMAIL_DOMAIN TURNSTILE_SECRET_KEY VOTER_FRONTEND_URL ADMIN_FRONTEND_URL METRICS_TOKEN POSTGRES_PASSWORD FRONTEND_DIST_PATH ADMIN_DIST_PATH; do
  grep -Eq "^${key}=.+" "$ENV_FILE" && pass "$key is set" || fail "$key is missing or empty"
done

value() { grep -E "^$1=" "$ENV_FILE" | head -1 | cut -d= -f2-; }
for key in JWT_SECRET RECEIPT_SECRET_KEY RECEIPT_SALT KPU_MASTER_SECRET BAWASLU_AUDIT_SECRET METRICS_TOKEN; do
  v="$(value "$key")"
  [ "${#v}" -ge 32 ] && pass "$key length is sufficient" || fail "$key is shorter than 32 characters"
done

[ "$(value KPU_MASTER_SECRET)" != "$(value BAWASLU_AUDIT_SECRET)" ] && pass 'quorum secrets differ' || fail 'quorum secrets are identical'
grep -Eq '^SERVER_ENV=production$' "$ENV_FILE" && pass 'SERVER_ENV=production' || fail 'SERVER_ENV must be production'
grep -Eq '^DB_AUTO_MIGRATE=false$' "$ENV_FILE" && pass 'DB_AUTO_MIGRATE=false' || fail 'DB_AUTO_MIGRATE must be false'
grep -Eq '^SEED_DEV_DATA=false$' "$ENV_FILE" && pass 'SEED_DEV_DATA=false' || fail 'SEED_DEV_DATA must be false'
grep -Eq '^REDIS_REQUIRED=true$' "$ENV_FILE" && pass 'REDIS_REQUIRED=true' || fail 'REDIS_REQUIRED must be true'
grep -Eq '^MCP_ALLOW_MOCK_LOGIN=false$' "$ENV_FILE" && pass 'MCP mock login disabled' || fail 'MCP_ALLOW_MOCK_LOGIN must be false'

for command in docker curl openssl; do
  command -v "$command" >/dev/null 2>&1 && pass "$command installed" || fail "$command not found"
done

docker compose -f "$ROOT_DIR/deploy/docker-compose.production.yml" --env-file "$ENV_FILE" config >/dev/null 2>&1 && pass 'docker compose config valid' || fail 'docker compose config invalid'

tls_mode="$(value TLS_TERMINATION || true)"
tls_mode="${tls_mode:-cloudflare-tunnel}"
if [ "$tls_mode" = "nginx" ]; then
  cert="$(value TLS_CERT_PATH)"
  key="$(value TLS_KEY_PATH)"
  [ -n "$cert" ] && [ -f "$cert" ] && pass 'TLS certificate exists' || fail "TLS certificate missing: ${cert:-unset}"
  [ -n "$key" ] && [ -f "$key" ] && pass 'TLS private key exists' || fail "TLS private key missing: ${key:-unset}"
else
  pass "TLS termination mode: ${tls_mode} (handled at Cloudflare Tunnel)"
fi
frontend="$(value FRONTEND_DIST_PATH)"
admin="$(value ADMIN_DIST_PATH)"
[ -d "$frontend" ] && pass 'voter frontend artifact exists' || fail "voter frontend artifact missing: $frontend"
[ -d "$admin" ] && pass 'admin frontend artifact exists' || fail "admin frontend artifact missing: $admin"

[ "$failures" -eq 0 ] && { echo 'VPS preflight passed.'; exit 0; }
echo "$failures VPS preflight check(s) failed. Fix before deployment."
exit 1
