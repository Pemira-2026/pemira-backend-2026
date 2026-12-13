#!/usr/bin/env bash
# =============================================================================
# PEMIRA 2026 - DOCKER-USER ingress filter (Cloudflare-only on 80/443)
# =============================================================================
# Why this exists:
#   pemira_nginx publishes "80:80" on 0.0.0.0. Docker DNATs published ports in
#   the nat table and forwards the packets through FORWARD, so UFW (which only
#   filters INPUT) never sees them: "curl -I http://<vps-ip>" reaches nginx
#   directly, bypassing Cloudflare. The DOCKER-USER chain is evaluated before
#   Docker's own rules, so an allowlist here is the correct enforcement point.
#
# Policy:
#   - traffic belonging to established/related connections: accepted
#   - loopback (host -> 127.0.0.1:8081 / :5174 / container healthchecks): accepted
#   - tcp/80,443 arriving on the public interface from a Cloudflare edge CIDR: accepted
#   - tcp/80,443 arriving on the public interface from anywhere else: DROP
#   - everything else: untouched (RETURN) so Redis/Postgres are unaffected
#
# Fail-safe: if no usable IPv4 allowlist can be obtained (download fails and no
#   cached copy exists), the script exits non-zero and leaves DOCKER-USER
#   untouched. Installing the DROP rule without an allowlist would blackhole the
#   public site, which is worse than briefly leaving the origin reachable.
#
# Idempotent: the chain is rebuilt from scratch on every run, so it can be
#   re-run after a Docker restart or a Cloudflare IP range change.
#
# IPv6: rules are also applied to ip6tables DOCKER-USER when the chain exists
#   and an allowlist is available (this host has no global IPv6 today, so the
#   rules are dormant but ready).
# =============================================================================
set -euo pipefail

IFACE="${PEMIRA_PUBLIC_IFACE:-eth0}"
CACHE_DIR="${PEMIRA_FW_CACHE_DIR:-/var/lib/pemira}"
V4_LIST="${CACHE_DIR}/cloudflare-ips-v4.txt"
V6_LIST="${CACHE_DIR}/cloudflare-ips-v6.txt"
V4_URL="https://www.cloudflare.com/ips-v4"
V6_URL="https://www.cloudflare.com/ips-v6"
PORTS="80,443"

log() { printf '%s pemira-docker-firewall: %s\n' "$(date -u +%FT%TZ)" "$*"; }

mkdir -p "$CACHE_DIR"

fetch_list() { # $1=url  $2=destination
  local url="$1" dest="$2" tmp
  tmp="$(mktemp "${CACHE_DIR}/.cloudflare-ips.XXXXXX")"
  if curl -fsS --max-time 20 --retry 2 "$url" -o "$tmp" \
     && [ -s "$tmp" ] \
     && ! grep -Eqv '^[0-9a-fA-F:.]+/[0-9]+$' "$tmp"; then
    # Cloudflare's published list has no trailing newline; without one the
    # last CIDR is silently skipped by `while read`, which would drop a real
    # Cloudflare range. Normalise the cache file.
    if [ -n "$(tail -c 1 "$tmp")" ]; then printf '\n' >> "$tmp"; fi
    install -m 0644 "$tmp" "$dest"
    log "refreshed $(basename "$dest") ($(grep -c . "$dest") CIDRs)"
  else
    log "WARN: could not refresh $(basename "$dest"); falling back to cache"
  fi
  rm -f "$tmp"
}

fetch_list "$V4_URL" "$V4_LIST"
fetch_list "$V6_URL" "$V6_LIST"

iptables -n -L DOCKER-USER >/dev/null 2>&1 \
  || { log "FATAL: iptables chain DOCKER-USER not present (is Docker running?)"; exit 1; }

if [ ! -s "$V4_LIST" ]; then
  log "FATAL: no IPv4 Cloudflare allowlist (download and cache both unavailable); DOCKER-USER left untouched"
  exit 1
fi

# --- IPv4 --------------------------------------------------------------------
iptables -F DOCKER-USER
iptables -A DOCKER-USER -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN
iptables -A DOCKER-USER -i lo -j RETURN
while read -r cidr || [ -n "$cidr" ]; do
  [ -n "$cidr" ] || continue
  iptables -A DOCKER-USER -i "$IFACE" -s "$cidr" -p tcp -m multiport --dports "$PORTS" -j RETURN
done < "$V4_LIST"
iptables -A DOCKER-USER -i "$IFACE" -p tcp -m multiport --dports "$PORTS" -j DROP
iptables -A DOCKER-USER -j RETURN

# --- IPv6 --------------------------------------------------------------------
if ip6tables -n -L DOCKER-USER >/dev/null 2>&1; then
  if [ -s "$V6_LIST" ]; then
    ip6tables -F DOCKER-USER
    ip6tables -A DOCKER-USER -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN
    ip6tables -A DOCKER-USER -i lo -j RETURN
    while read -r cidr || [ -n "$cidr" ]; do
      [ -n "$cidr" ] || continue
      ip6tables -A DOCKER-USER -i "$IFACE" -s "$cidr" -p tcp -m multiport --dports "$PORTS" -j RETURN
    done < "$V6_LIST"
    ip6tables -A DOCKER-USER -i "$IFACE" -p tcp -m multiport --dports "$PORTS" -j DROP
    ip6tables -A DOCKER-USER -j RETURN
    log "IPv6 DOCKER-USER rebuilt ($(grep -c . "$V6_LIST") CIDRs)"
  else
    log "WARN: no IPv6 allowlist; ip6tables DOCKER-USER left untouched"
  fi
else
  log "WARN: ip6tables chain DOCKER-USER not present; skipping IPv6"
fi

log "applied: interface=${IFACE} ports=${PORTS} cloudflare_v4=$(grep -c . "$V4_LIST")"
