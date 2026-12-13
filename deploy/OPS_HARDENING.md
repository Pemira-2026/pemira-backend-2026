# OPS: ingress hardening, monitoring, backup (2026-12-10)

Host: `pemira2026` (139.190.108.88). All paths below are the deployed ones.

## 1. Direct-to-origin access is blocked (DOCKER-USER)

`pemira_nginx` publishes `0.0.0.0:80`, so Docker DNATs those packets straight into
the FORWARD chain and UFW (INPUT-only) never sees them. The allowlist now lives in
`DOCKER-USER`: only Cloudflare edge CIDRs may reach tcp/80,443 on `eth0`; everything
else is dropped. Loopback and established flows are untouched, so the host-local
`127.0.0.1:8081` / `127.0.0.1:5174` paths keep working.

- script: `/usr/local/sbin/pemira-docker-firewall.sh` (source: `deploy/scripts/pemira-docker-firewall.sh`)
- unit: `pemira-docker-firewall.service` (oneshot, `RemainAfterExit=yes`, `After=docker.service`)
- allowlist cache: `/var/lib/pemira/cloudflare-ips-v{4,6}.txt`, refreshed from
  `https://www.cloudflare.com/ips-v4` / `-v6` on every run
- fail-safe: if download *and* cache are both unusable the script exits non-zero and
  leaves `DOCKER-USER` untouched (never installs a DROP with no allowlist)

Run / verify / roll back:

```bash
sudo systemctl restart pemira-docker-firewall.service
sudo iptables -S DOCKER-USER
sudo iptables -L DOCKER-USER -n -v
# rollback: rules are rebuilt from scratch on every run, so to open again:
sudo iptables -F DOCKER-USER
```

Test from an external host (not the VPS — host-local traffic matches `-i lo`):

```bash
curl -m 5 http://139.190.108.88/   # must time out
```

Re-run after a Docker daemon restart or a Cloudflare range change. If the edge ranges
change and the cache is stale, the boot unit refreshes them automatically.

## 2. Prometheus + metrics token

- token file: `deploy/monitoring/pemira_metrics_token`, mode `0400`, owner `65534:65534`
  (the `prom/prometheus` image runs as `nobody`; a root-owned 0400 file is unreadable
  inside the container). Content is the `METRICS_TOKEN` from `.env.production`, no
  trailing newline. Git-ignored.
- start: `docker compose -f deploy/docker-compose.production.yml --env-file deploy/.env.production --profile monitoring up -d prometheus`
- exposed only on `127.0.0.1:9090`; nginx already 403s `/metrics` at the edge.

```bash
curl -s http://127.0.0.1:9090/-/healthy
curl -s http://127.0.0.1:9090/api/v1/targets | jq -r '.data.activeTargets[] | "\(.labels.job) \(.health)"'
```

## 3. PostgreSQL backup (local) + optional R2 offsite

- env: `/etc/pemira/backup.env` (`root:pemira 0640`, read by systemd before dropping to `User=pemira`)
- units: `/etc/systemd/system/pemira-backup.{service,timer}`; daily 01:30 Asia/Jakarta,
  `Persistent=true` (a missed window runs on next boot)
- script: `/opt/pemira/pemira-backend/deploy/scripts/backup-postgres.sh` — note the
  `ExecStart` path differs from the stub in `deploy/systemd/`, which pointed at
  `/opt/pemira/deploy/scripts/...` (does not exist on this host)
- retention: `RETENTION_DAYS=14`, artifacts `pemira-<UTC>.dump` + `.sha256` in `/var/backups/pemira`

```bash
sudo systemctl start pemira-backup.service
sudo journalctl -u pemira-backup.service -n 50 --no-pager
systemctl list-timers pemira-backup.timer
deploy/scripts/verify-backup.sh /var/backups/pemira/<file>.dump   # exits 0 only on PASS
```

`verify-backup.sh` falls back to `docker exec ... pg_restore --list` because the host has
no PostgreSQL client packages. It also exits 0 on success — the original version exited 1
because its EXIT trap ended on a failed `[ -n "" ]` test.

### Enabling R2 offsite

Credentials are not on the host yet. Fill two values, then enable the remote:

```bash
sudo -u pemira nano /home/pemira/.config/rclone/rclone.conf   # 0600, template in place
sudo -u pemira rclone lsd pemira-offsite:
sudo sed -i 's/^# RCLONE_REMOTE=/RCLONE_REMOTE=/' /etc/pemira/backup.env
sudo systemctl start pemira-backup.service
```

The bucket stays private; `backup-postgres.sh` copies with `--immutable`. Leave
`RCLONE_REMOTE` commented out until the keys are verified — with `set -e` an offsite
failure fails the whole unit.

## Known issue outside this stack

`https://pemira.pnj.ac.id` and `https://api-pemira.pnj.ac.id` return Cloudflare's
"Sorry, you have been blocked" (403) for the operator's clients, and nginx logs show
no requests from Cloudflare edge IPs at all: the block is a zone firewall rule on the
PNJ-managed Cloudflare zone, not the origin. The origin itself serves correctly
(`curl -H 'Host: pemira.pnj.ac.id' http://127.0.0.1:8081/` → 200). The zone owner
(UPT TIK / Cloudflare PNJ) must adjust that rule; the origin cannot fix it.
