# Catatan Sebelum Setup VPS

## Untuk Rafi — Developer Deployment PEMIRA 2026

Dokumen ini harus dibaca sebelum melakukan setup backend PEMIRA 2026 ke VPS.

## 1. Tujuan deployment

Backend PEMIRA 2026 akan dipasang pada VPS untuk environment production dengan komponen:

- Go API backend
- PostgreSQL
- Redis
- Nginx reverse proxy
- HTTPS/TLS
- Docker Compose
- Backup database
- Monitoring dan healthcheck

Deployment harus dilakukan secara bertahap dan tidak boleh dianggap selesai hanya karena container berhasil berjalan.

## 2. Status kode saat ini

Validasi yang sudah dilakukan di komputer development:

- `go test ./...` — lulus
- `go vet ./...` — lulus
- `go build ./...` — lulus
- `bash -n deploy/scripts/vps-preflight.sh` — lulus

Catatan:

- Backend belum divalidasi penuh pada VPS.
- Koneksi database development sebelumnya gagal autentikasi.
- Kredensial database production harus dibuat atau dikonfirmasi ulang.
- `go test -race ./...` belum dijalankan karena environment development tidak mengaktifkan CGO.

## 3. Dokumen dan script yang wajib dibaca

Baca dari repository `pemira-backend`:

1. `deploy/HANDOFF_RAFFI.md`
2. `deploy/DEPLOYMENT_RUNBOOK.md`
3. `deploy/scripts/vps-preflight.sh`
4. `deploy/BACKUP_RESTORE.md`
5. `deploy/MONITORING.md`

Jangan langsung menjalankan deployment sebelum memahami urutan dan stop condition pada dokumen tersebut.

## 4. Informasi VPS yang harus dikonfirmasi

Sebelum setup, siapkan atau konfirmasi:

- IP VPS dan akses SSH.
- OS dan versi Linux.
- Minimal kapasitas yang disarankan: 4 vCPU dan 8 GB RAM.
- Ketersediaan Docker Engine dan Docker Compose plugin.
- Status update/security patch VPS.
- Status sinkronisasi waktu server.
- Port publik yang diizinkan, minimal 80 dan 443.
- Lokasi penyimpanan backup.
- CIDR monitoring jika monitoring berasal dari jaringan terpisah.
- Apakah PostgreSQL dan Redis berjalan di Docker atau menggunakan layanan eksternal.
- Apakah tersedia staging environment sebelum production.

## 5. Domain dan DNS

Harus ada domain publik untuk dua layanan berikut, sedangkan admin console diakses privat lewat SSH tunnel:

- Domain voter/frontend: `pemira.pnj.ac.id`
- Domain API: `api.pemira.pnj.ac.id`
- Admin console (privat, SSH port-forward saja): `http://localhost:5174` (`127.0.0.1:5174` di VPS)

Pastikan:

- DNS / Cloudflare Tunnel mengarah ke VPS (`127.0.0.1:8081`) dengan benar.
- Domain API (`https://api.pemira.pnj.ac.id/api/v1/auth/google/callback`) terdaftar pada Google OAuth redirect URI.
- `VOTER_FRONTEND_URL=https://pemira.pnj.ac.id` dan `ADMIN_FRONTEND_URL=http://localhost:5174` masuk konfigurasi CORS.
- `VOTER_FRONTEND_URL`, `GOOGLE_REDIRECT_URL`, dan `DATABASE_URL` tidak memakai `localhost` atau `127.0.0.1`.

## 6. Secret dan kredensial production

Secret tidak boleh dikirim melalui chat, dimasukkan ke Git, atau ditulis di dokumen handoff.

Buat dan isi langsung di VPS atau melalui secret manager:

- `DATABASE_URL` atau kredensial PostgreSQL.
- `DB_PASSWORD` dan `POSTGRES_PASSWORD`.
- `REDIS_PASSWORD`.
- `JWT_SECRET`.
- `RECEIPT_SECRET_KEY`.
- `RECEIPT_SALT`.
- `KPU_MASTER_SECRET`.
- `BAWASLU_AUDIT_SECRET`.
- `GOOGLE_CLIENT_SECRET`.
- `TURNSTILE_SECRET_KEY`.
- `METRICS_TOKEN`.

Generate secret acak dengan:

```bash
openssl rand -base64 48
```

Ketentuan penting:

- `KPU_MASTER_SECRET` dan `BAWASLU_AUDIT_SECRET` harus berbeda.
- Secret quorum disimpan oleh dua pihak berbeda: KPU dan Bawaslu.
- Jangan gunakan nilai `CHANGEME`, secret contoh, atau secret development.
- Jangan gunakan Cloudflare Turnstile test key di production.
- File `.env.production` harus memiliki permission `600`.
- File `.env.production` tidak boleh di-commit atau dikirim ke repository publik.

## 7. Invariant production yang wajib aktif

Pastikan nilai berikut ada di `.env.production`:

```env
SERVER_ENV=production
DB_AUTO_MIGRATE=false
SEED_DEV_DATA=false
REDIS_REQUIRED=true
MCP_ALLOW_MOCK_LOGIN=false
```

Default MCP production harus read-only:

```env
MCP_OPERATOR_ROLE=readonly
MCP_ALLOW_VOTE_SUBMIT=false
MCP_ALLOW_TALLY=false
MCP_ALLOW_CONFIG_MUTATION=false
MCP_ALLOW_AUDIT_LOGS=false
MCP_ALLOW_LOOKUP_VOTER=false
```

Jangan mengaktifkan flag `MCP_ALLOW_*` tanpa persetujuan tertulis dan prosedur operasional yang jelas.

## 8. Urutan setup yang harus diikuti

### A. Checkout release

Gunakan tag atau commit yang sudah disetujui, bukan branch yang berubah-ubah:

```bash
cd /opt/pemira
 git clone <URL_REPOSITORY_BACKEND> pemira-backend
cd pemira-backend
git fetch --tags
git checkout <TAG_ATAU_COMMIT_RELEASE>
git rev-parse HEAD
```

Catat hasil `git rev-parse HEAD` sebagai identitas release deployment.

### B. Siapkan environment

```bash
cp .env.production.example .env.production
chmod 600 .env.production
${EDITOR:-vi} .env.production
```

Isi semua nilai production. Jangan menghapus validasi hanya agar preflight lulus.

### C. Siapkan artifact frontend

Build frontend dan admin menggunakan environment production, lalu letakkan hasil build sesuai path pada `.env.production`:

```bash
mkdir -p /opt/pemira/artifacts/frontend-dist
mkdir -p /opt/pemira/artifacts/admin-dist
```

Pastikan direktori tersebut berisi artifact hasil build yang benar.

### D. Jalankan preflight

Dari root repository backend:

```bash
chmod +x deploy/scripts/*.sh
./deploy/scripts/vps-preflight.sh .env.production
```

Jika ada `FAIL`, deployment harus berhenti. Perbaiki penyebabnya terlebih dahulu.

### E. Validasi Docker Compose

```bash
docker compose \
  -f deploy/docker-compose.production.yml \
  --env-file .env.production config >/dev/null
```

### F. Jalankan migration

Migration harus dijalankan secara eksplisit sebelum API production aktif:

```bash
./deploy/scripts/migrate.sh
```

Setelah itu, pastikan tabel `schema_migrations` mencatat seluruh file migration.

### G. Start service

```bash
docker compose \
  -f deploy/docker-compose.production.yml \
  --env-file .env.production up -d --build

docker compose \
  -f deploy/docker-compose.production.yml \
  --env-file .env.production ps
```

### H. Jalankan healthcheck

```bash
API_BASE=https://api.<DOMAIN_KAMPUS> \
METRICS_TOKEN='<METRICS_TOKEN>' \
./deploy/scripts/healthcheck.sh
```

Baca juga log API jika healthcheck gagal:

```bash
docker compose \
  -f deploy/docker-compose.production.yml \
  --env-file .env.production logs --tail=100 api
```

## 9. Aturan jaringan dan firewall

Yang boleh terbuka ke Internet publik hanya reverse proxy:

- TCP 80
- TCP 443

Yang tidak boleh terbuka ke Internet publik:

- PostgreSQL: `5432`
- Redis: `6379`
- Go API: `8080`
- Prometheus: `9090`

Jalankan firewall sesuai runbook:

```bash
sudo SSH_PORT=22 MONITORING_CIDR=<CIDR_MONITORING> \
  ./deploy/scripts/firewall-ufw.sh
```

Verifikasi listening socket dan firewall setelah setup.

## 10. Backup dan monitoring

Sebelum go-live:

- Backup database harus berhasil dibuat.
- Backup harus memiliki checksum.
- Backup harus disimpan di lokasi yang aman/offsite.
- Restore drill harus berhasil dilakukan.
- Backup timer harus aktif.
- Monitoring API harus aktif.
- Alert API down harus diuji.
- Token metrics tidak boleh dimasukkan ke Git.

Contoh instalasi timer backup:

```bash
sudo install -m 0644 deploy/systemd/pemira-backup.service \
  /etc/systemd/system/
sudo install -m 0644 deploy/systemd/pemira-backup.timer \
  /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now pemira-backup.timer
sudo systemctl start pemira-backup.service
```

## 11. Acceptance checklist

Deployment belum selesai sebelum semua poin berikut diverifikasi:

- [ ] VPS dapat diakses melalui SSH.
- [ ] Docker dan Docker Compose tersedia.
- [ ] DNS voter, admin, dan API resolve ke VPS yang benar.
- [ ] HTTPS aktif dengan certificate valid.
- [ ] `vps-preflight.sh` lulus tanpa `FAIL`.
- [ ] Docker Compose config lulus.
- [ ] Semua migration berhasil.
- [ ] `schema_migrations` berisi seluruh migration.
- [ ] PostgreSQL sehat.
- [ ] Redis sehat dan wajib digunakan.
- [ ] API readiness healthcheck lulus.
- [ ] Voter frontend dapat dibuka melalui HTTPS.
- [ ] Admin frontend dapat dibuka melalui HTTPS.
- [ ] Endpoint admin tanpa token mengembalikan `401`.
- [ ] Google OAuth redirect URI sesuai persis.
- [ ] Turnstile production berhasil diverifikasi.
- [ ] Port database, Redis, API internal, dan Prometheus tidak publik.
- [ ] Backup berhasil dibuat.
- [ ] Restore drill berhasil.
- [ ] Monitoring dan alert berhasil diuji.
- [ ] Tidak ada secret pada Git, image layer, log, atau evidence.
- [ ] Commit/tag release dicatat.
- [ ] Bukti deployment disimpan untuk persetujuan KPU/Bawaslu/UPT TIK.

## 12. Informasi yang harus dilaporkan setelah setup

Rafi diminta melaporkan:

1. IP/hostname VPS.
2. OS dan versi.
3. Commit/tag yang dideploy.
4. Hasil `vps-preflight.sh`.
5. Hasil migration.
6. Hasil `docker compose ps`.
7. Hasil healthcheck API.
8. Status HTTPS dan DNS.
9. Status PostgreSQL dan Redis.
10. Status backup dan hasil restore drill.
11. Status monitoring dan alert.
12. Daftar masalah yang masih terbuka.

Jangan kirim isi secret, private key, atau file `.env.production` dalam laporan.

## 13. Kondisi yang mengharuskan deployment dihentikan

Hentikan deployment jika:

- Ada `FAIL` dari preflight.
- Ada placeholder `CHANGEME`.
- Database tidak dapat diakses atau migration gagal.
- Redis tidak aktif di production.
- TLS belum valid.
- Domain belum benar.
- Port internal terbuka publik.
- Mock login aktif di production.
- Backup belum berhasil.
- Restore drill belum dilakukan.
- Ada secret yang masuk ke Git atau log.
- Healthcheck API gagal.

## 14. Referensi

- `deploy/HANDOFF_RAFFI.md`
- `deploy/DEPLOYMENT_RUNBOOK.md`
- `deploy/BACKUP_RESTORE.md`
- `deploy/MONITORING.md`
- `deploy/EVIDENCE_TEMPLATE.md`
- `deploy/security/SECURITY_AUDIT_CHECKLIST.md`
- `deploy/loadtest/README.md`
