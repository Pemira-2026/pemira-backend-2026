# Handoff Deployment VPS — PEMIRA Backend 2026

Dokumen ini untuk Rafi sebagai developer yang melakukan setup di VPS.
Backend belum boleh dianggap production-ready sebelum seluruh gate pada dokumen ini lulus.

## Status repository

Sudah tersedia:

- Go API backend pada `cmd/api`.
- SQL migration pada `internal/database/migrations`.
- Dockerfile pada `docker/Dockerfile`.
- Production compose pada `deploy/docker-compose.production.yml`.
- Reverse proxy template pada `deploy/nginx/pemira.conf`.
- Script preflight, migration, backup/restore, healthcheck, firewall, dan monitoring.
- Runbook lengkap pada `deploy/DEPLOYMENT_RUNBOOK.md`.

Validasi lokal terakhir:

- `go test ./...` — lulus.
- `go vet ./...` — lulus.
- `go build ./...` — lulus.
- `go test -race ./...` — belum dijalankan karena mesin development tidak mengaktifkan CGO.

## Hal yang jangan dilakukan

- Jangan menyalin `.env` development ke VPS.
- Jangan commit atau mengirim `.env.production` melalui Git/chat.
- Jangan memakai secret contoh, password database lama, Turnstile test key, atau `localhost` sebagai URL production.
- Jangan membuka port PostgreSQL `5432`, Redis `6379`, atau API `8080` ke Internet.
- Jangan mengaktifkan `MCP_ALLOW_*` di production tanpa persetujuan tertulis KPU + Bawaslu.
- Jangan menjalankan `DB_AUTO_MIGRATE=true` di production.

## Akses VPS Produksi (Biznet Gio)

- **Status Instance:** Active (24 Nov 2026 – 24 Dec 2026)
- **Paket:** Biznet Gio NEO Lite MS 4.4 (West Java)
- **Spesifikasi:** 4 vCPU, 4 GB RAM, 60 GB SSD
- **OS:** Ubuntu 24.04 LTS
- **IP VPS:** `139.190.108.88`
- **SSH/Console User:** `pemira`
- **Autentikasi SSH:** **SSH Key only** (`PasswordAuthentication no`; key `aurakha-pemira-2026` & `stis@Raffic` sudah terdaftar).
- **Login Command:**
  ```bash
  ssh pemira@139.190.108.88
  ```
- **Akses Admin Console (SSH Port Forwarding — tidak diekspos ke publik):**
  ```bash
  ssh -N -L 5174:127.0.0.1:5174 pemira@139.190.108.88
  # Buka di browser: http://localhost:5174
  ```

## Data yang harus disiapkan sebelum setup

Isi nilai nyata berikut melalui secret manager atau file `.env.production` di VPS dengan permission `600`:

1. Domain publik voter (`pemira.pnj.ac.id`) dan API (`api.pemira.pnj.ac.id`); admin diakses privat lewat SSH tunnel (`http://localhost:5174`).
2. IP/hostname VPS dan akses SSH.
3. DNS/Cloudflare Tunnel untuk `pemira.pnj.ac.id` dan `api.pemira.pnj.ac.id`.
4. Konfigurasi Cloudflare Tunnel (`127.0.0.1:8081`); port 80/443 VPS tetap tertutup.
5. PostgreSQL production: host, port, database, user, password, dan SSL mode.
6. Redis production: host, port, password.
7. Google OAuth client ID/secret dan redirect URI yang sama persis dengan domain API.
8. Domain email kampus yang sah.
9. Cloudflare Turnstile site key dan secret key production.
10. Secret acak dan berbeda untuk `JWT_SECRET`, `RECEIPT_SECRET_KEY`, `RECEIPT_SALT`, `KPU_MASTER_SECRET`, `BAWASLU_AUDIT_SECRET`, dan `METRICS_TOKEN`.
11. Lokasi hasil build frontend dan admin frontend.
12. Lokasi penyimpanan backup terenkripsi dan kontak alert monitoring.

Generate secret di VPS atau workstation tepercaya, jangan gunakan nilai dari contoh:

```bash
openssl rand -base64 48
```

`KPU_MASTER_SECRET` dan `BAWASLU_AUDIT_SECRET` wajib disimpan oleh dua pihak berbeda.

## Langkah setup di VPS

Contoh direktori target: `/opt/pemira`.

```bash
sudo mkdir -p /opt/pemira
sudo chown -R "$USER":"$USER" /opt/pemira
cd /opt/pemira
git clone <URL_REPOSITORY_BACKEND> pemira-backend
cd pemira-backend
```

Pastikan checkout ke commit/tag yang disetujui, bukan branch yang berubah-ubah:

```bash
git fetch --tags
git checkout <TAG_ATAU_COMMIT_RELEASE>
git rev-parse HEAD
```

Siapkan environment production:

```bash
cp .env.production.example .env.production
chmod 600 .env.production
${EDITOR:-vi} .env.production
```

Isi semua placeholder. Nilai `POSTGRES_PASSWORD` harus sama dengan password yang dipakai di `DATABASE_URL` bila PostgreSQL dijalankan oleh compose.

## Build frontend

Build dilakukan di CI/build host atau VPS yang sudah memiliki Node.js:

```bash
cd /opt/pemira

cd pemira-frontend
VITE_API_BASE_URL=https://api.<DOMAIN_KAMPUS>/api/v1 \
VITE_TURNSTILE_SITE_KEY=<TURNSTILE_SITE_KEY_PRODUCTION> \
npm ci && npm run build

cd ../pemira-admin
VITE_API_BASE_URL=https://api.<DOMAIN_KAMPUS>/api/v1 \
npm ci && npm run build
```

Salin hasil build ke lokasi yang sama dengan nilai pada environment:

```bash
mkdir -p /opt/pemira/artifacts/frontend-dist /opt/pemira/artifacts/admin-dist
# Salin isi pemira-frontend/dist ke frontend-dist
# Salin isi pemira-admin/dist ke admin-dist
```

## Preflight wajib

Jalankan dari root `pemira-backend`, di Linux VPS:

```bash
cd /opt/pemira/pemira-backend
chmod +x deploy/scripts/*.sh
./deploy/scripts/preflight.sh .env.production
```

Jangan lanjut jika ada `FAIL`. Warning tentang file TLS atau dist hanya boleh diterima sebelum artifact tersebut benar-benar dipasang; sebelum boot production keduanya harus ada.

Validasi compose:

```bash
docker compose -f deploy/docker-compose.production.yml \
  --env-file .env.production config >/dev/null
```

## Database dan startup

Production menggunakan migration eksplisit:

```bash
./deploy/scripts/migrate.sh
```

Setelah migration sukses:

```bash
docker compose -f deploy/docker-compose.production.yml \
  --env-file .env.production up -d --build

docker compose -f deploy/docker-compose.production.yml \
  --env-file .env.production ps
```

Jangan menganggap `up -d` sukses sebagai bukti aplikasi sehat. Lanjutkan dengan healthcheck:

```bash
API_BASE=https://api.<DOMAIN_KAMPUS> \
METRICS_TOKEN='<METRICS_TOKEN>' \
./deploy/scripts/healthcheck.sh
```

## Firewall dan jaringan

```bash
sudo SSH_PORT=22 MONITORING_CIDR=<CIDR_MONITORING> \
  ./deploy/scripts/firewall-ufw.sh
```

Verifikasi bahwa hanya port publik yang diperlukan yang terbuka:

```bash
ss -lntp
```

PostgreSQL, Redis, dan port API internal tidak boleh bind ke Internet publik.

## Backup dan monitoring

Sebelum go-live:

```bash
sudo install -m 0644 deploy/systemd/pemira-backup.service \
  /etc/systemd/system/
sudo install -m 0644 deploy/systemd/pemira-backup.timer \
  /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now pemira-backup.timer
sudo systemctl start pemira-backup.service
```

Lakukan restore drill menggunakan `deploy/BACKUP_RESTORE.md` dan simpan buktinya.

Jika monitoring diaktifkan:

```bash
install -m 0400 /dev/stdin deploy/monitoring/pemira_metrics_token <<< "$METRICS_TOKEN"
docker compose -f deploy/docker-compose.production.yml \
  --env-file .env.production --profile monitoring up -d prometheus
```

Token metrics tidak boleh dimasukkan ke Git.

## Acceptance checklist sebelum diserahkan

- [ ] DNS voter/admin/API resolve ke VPS yang benar.
- [ ] HTTPS aktif dan certificate valid.
- [ ] `preflight.sh` tidak menghasilkan `FAIL`.
- [ ] Migration selesai dan `schema_migrations` berisi seluruh migration.
- [ ] API readiness healthcheck lulus.
- [ ] Voter frontend dapat memuat API melalui HTTPS.
- [ ] Admin endpoint tanpa token menghasilkan `401`.
- [ ] Google OAuth redirect URI sesuai persis.
- [ ] Turnstile production berhasil diverifikasi.
- [ ] Redis aktif dan wajib digunakan di production.
- [ ] Port database, Redis, dan API internal tidak publik.
- [ ] Backup berhasil dibuat, checksum diverifikasi, dan restore drill selesai.
- [ ] Monitoring dan alert diuji.
- [ ] Load test staging dan double-submit drill selesai.
- [ ] Tidak ada secret pada Git, image layer, log, atau evidence artifact.
- [ ] Commit/tag release dan hasil healthcheck dicatat pada evidence deployment.

## Temuan yang perlu diperhatikan

Koneksi database development saat ini gagal autentikasi ke Supabase. Itu bukan konfigurasi yang boleh dibawa ke VPS. Rafi wajib memasukkan kredensial database production/staging yang baru dan menguji koneksi dengan migration sebelum menjalankan API.

Environment Windows development tidak menyediakan CGO sehingga race test belum dijalankan. Jalankan pada Linux CI/VPS staging dengan toolchain yang mendukung CGO jika race test diperlukan.

## Referensi

- `deploy/DEPLOYMENT_RUNBOOK.md`
- `deploy/BACKUP_RESTORE.md`
- `deploy/MONITORING.md`
- `deploy/EVIDENCE_TEMPLATE.md`
- `deploy/security/SECURITY_AUDIT_CHECKLIST.md`
- `deploy/loadtest/README.md`
