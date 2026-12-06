#!/usr/bin/env bash
# =============================================================================
# PEMIRA 2026 - One-time Ubuntu 24.04 VPS bootstrap (Cloudflare Tunnel mode)
# =============================================================================
# Run as root / sudo on a fresh VPS:
#   sudo ./deploy/scripts/vps-bootstrap.sh
#
# Prepares:
#   - 4 GB swap file (for 4 GB RAM VPS safety)
#   - Base security & ops packages (ufw, fail2ban, jq, rclone, curl, openssl)
#   - Docker Engine + Docker Compose plugin
#   - /opt/pemira, /var/backups/pemira, /var/log/pemira, /etc/pemira directories
#   - UFW baseline firewall (SSH-only inbound; 80/443 remain closed)
#
# Leaves SSH key hardening (/etc/ssh/sshd_config) and cloudflared setup
# untouched for the infra lead.
# =============================================================================
set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
  echo "ERROR: Run as root (e.g. sudo $0)" >&2
  exit 1
fi

DEPLOY_USER="${DEPLOY_USER:-pemira}"
SWAP_SIZE="${SWAP_SIZE:-4G}"
SSH_PORT="${SSH_PORT:-22}"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

echo "=== [1/6] Ensuring ${SWAP_SIZE} swap file ==="
if swapon --show | grep -q '/'; then
  echo "Swap already active:"
  swapon --show
else
  fallocate -l "$SWAP_SIZE" /swapfile || dd if=/dev/zero of=/swapfile bs=1M count=4096
  chmod 600 /swapfile
  mkswap /swapfile
  swapon /swapfile
  if ! grep -q '^/swapfile ' /etc/fstab; then
    echo '/swapfile none swap sw 0 0' >> /etc/fstab
  fi
  printf 'vm.swappiness=10\n' > /etc/sysctl.d/99-pemira-swap.conf
  sysctl -p /etc/sysctl.d/99-pemira-swap.conf >/dev/null
  echo "Swap enabled: $(swapon --show --noheadings)"
fi

echo "=== [2/6] Installing base packages ==="
export DEBIAN_FRONTEND=noninteractive
apt-get update -y
apt-get install -y --no-install-recommends \
  ca-certificates curl gnupg lsb-release openssl jq ufw fail2ban rclone

systemctl enable --now fail2ban >/dev/null 2>&1 || true
timedatectl set-ntp true >/dev/null 2>&1 || true

echo "=== [3/6] Installing Docker Engine & Compose plugin ==="
if ! command -v docker >/dev/null 2>&1; then
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://download.docker.com/linux/ubuntu/gpg | gpg --dearmor -o /etc/apt/keyrings/docker.gpg
  chmod a+r /etc/apt/keyrings/docker.gpg
  # shellcheck disable=SC1091
  . /etc/os-release
  echo \
    "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/ubuntu ${VERSION_CODENAME} stable" \
    > /etc/apt/sources.list.d/docker.list
  apt-get update -y
  apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
  systemctl enable --now docker
else
  echo "Docker already installed: $(docker --version)"
fi

echo "=== [4/6] Preparing user & directories ==="
if ! id "$DEPLOY_USER" >/dev/null 2>&1; then
  useradd -m -s /bin/bash "$DEPLOY_USER"
fi
usermod -aG docker "$DEPLOY_USER"

mkdir -p \
  /opt/pemira \
  /opt/pemira/artifacts/frontend-dist \
  /opt/pemira/artifacts/admin-dist \
  /var/backups/pemira \
  /var/log/pemira \
  /etc/pemira

chown -R "${DEPLOY_USER}:${DEPLOY_USER}" /opt/pemira /var/backups/pemira /var/log/pemira
chmod 750 /var/backups/pemira /var/log/pemira /etc/pemira

echo "=== [5/6] Applying UFW firewall (SSH only) ==="
SSH_PORT="$SSH_PORT" bash "${SCRIPT_DIR}/firewall-ufw.sh"

echo "=== [6/6] Bootstrap complete ==="
echo "Next steps:"
echo "  1. Re-login as '${DEPLOY_USER}' so docker group membership takes effect."
echo "  2. Have infra lead install/enable cloudflared & SSH key hardening."
echo "  3. Generate env template secrets: ./deploy/scripts/init-env.sh"
echo "  4. Fill external secrets in deploy/.env.production, then run ./deploy/scripts/deploy-stack.sh"
