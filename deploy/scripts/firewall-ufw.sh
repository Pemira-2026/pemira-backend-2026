#!/usr/bin/env bash
# =============================================================================
# PEMIRA 2026 - Baseline UFW firewall (Cloudflare Tunnel single-host deployment)
# =============================================================================
# Run as root on the production host. Traffic enters exclusively through the
# outbound cloudflared tunnel, so public 80/443 and 9090 stay CLOSED.
# =============================================================================
set -euo pipefail

SSH_PORT="${SSH_PORT:-22}"

ufw default deny incoming
ufw default allow outgoing

ufw allow "${SSH_PORT}/tcp" comment 'SSH admin'

# HTTP/HTTPS (80/443), PostgreSQL (5432), Redis (6379), API (8080),
# Nginx tunnel/admin loopback (8081, 5174), and Prometheus (9090) must NEVER be opened
# to the public internet.

ufw --force enable
ufw status verbose

echo "UFW Cloudflare-Tunnel baseline applied. Verify only loopback/private listeners exist:"
echo "  ss -lntp | grep -E ':(80|443|5174|5432|6379|8080|8081|9090)'"
