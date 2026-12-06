# Catatan Setup Infrastruktur & Keamanan VPS (Cloudflare Tunnel)
**Untuk:** Raffi  
**Tujuan:** Mengamankan backend Pemira di VPS agar IP asli server tidak bocor ke publik (*prevent origin IP leak/bypass Cloudflare*) dan memastikan sistem aman dari serangan DDoS/brute force.

---

## Informasi Akses VPS (Biznet Gio)
* **Status:** Active (24 Nov 2026 – 24 Dec 2026)
* **Provider & Paket:** Biznet Gio NEO Lite MS 4.4 (West Java)
* **Spesifikasi:** 4 Core vCPU, 4 GB RAM, 60 GB SSD Storage
* **OS:** Ubuntu 24.04 LTS
* **IP Address:** `139.190.108.88`
* **SSH / Console Username:** `pemira`
* **Autentikasi SSH:** **SSH Key only** (`PasswordAuthentication no`; key `aurakha-pemira-2026` & `stis@Raffic` terdaftar di `~/.ssh/authorized_keys`).

### Perintah Login SSH:
```bash
ssh pemira@139.190.108.88
```

### Akses Admin Console (SSH Port Forwarding — Tidak Publik):
Panel admin (`pemira-admin`) tidak diekspos ke domain publik. Akses hanya lewat terowongan SSH:
```bash
ssh -N -L 5174:127.0.0.1:5174 pemira@139.190.108.88
# Lalu buka di browser: http://localhost:5174
```

---

## Ringkasan Konsep
Kita **tidak akan membuka port 80 / 443 VPS ke internet publik**. Sebagai gantinya, kita menggunakan **Cloudflare Tunnel (`cloudflared`)**.
* VPS hanya membuat koneksi keluar (*outbound*) yang aman ke jaringan Cloudflare.
* Semua request dari publik wajib melewati Cloudflare (Turnstile, DDoS protection, WAF) sebelum diteruskan ke backend.
* IP publik VPS tidak akan pernah muncul di DNS publik.

---
## Fase 1: Yang Disiapkan Sekarang (Sebelum Ada VPS)
*Dikerjakan langsung di Dashboard Cloudflare.*

1. **Arahkan Domain ke Cloudflare**
   - Pastikan nameserver domain kampus/pemira sudah diarahkan ke Cloudflare.

2. **Buka Menu Cloudflare Tunnel**
   - Di dashboard Cloudflare, buka menu sebelah kiri: **Zero Trust**.
   - Masuk ke **Networks** -> **Tunnels**.
   - Klik tombol **Create a Tunnel**, beri nama tunnel (contoh: `pemira-backend-tunnel`), lalu pilih opsi **Cloudflared**.

3. **Simpan Token Tunnel**
   - Cloudflare akan menampilkan perintah instalasi dan sebuah **TOKEN** unik (string acak panjang).
   - Salin dan simpan token tersebut di tempat aman untuk dipakai nanti saat VPS aktif.

4. **Atur Routing Domain (Public Hostname)**
   - Di tab **Public Hostname** pada tunnel yang baru dibuat, klik **Add a public hostname** untuk 2 domain publik (admin tetap di `127.0.0.1:5174` via SSH tunnel):
     - `pemira.pnj.ac.id` -> **Service Type:** `HTTP`, **URL:** `http://127.0.0.1:8081`
     - `api.pemira.pnj.ac.id` -> **Service Type:** `HTTP`, **URL:** `http://127.0.0.1:8081`
   - Klik **Save Hostname**.

---

## Fase 2: Yang Dikerjakan Saat VPS Sudah Aktif

1. **Instal & Jalankan Agen `cloudflared` di VPS**
   - Di terminal VPS (Linux), jalankan perintah instalasi dari Cloudflare (menggunakan token di Fase 1):
     ```bash
     # Contoh perintah resmi dari dashboard Cloudflare:
     curl -L --output cloudflared.deb https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64.deb
     sudo dpkg -i cloudflared.deb
     sudo cloudflared service install <TOKEN_DARI_FASE_1>
     ```
   - Cek dashboard Cloudflare: status tunnel akan otomatis berubah menjadi **Healthy (Hijau)**.

2. **Kunci Firewall VPS (Sangat Penting)**
   - Karena trafik masuk lewat Cloudflare Tunnel, VPS **tidak perlu membuka port HTTP/HTTPS (80/443)** ke publik.
   - Aktifkan UFW (Firewall Ubuntu/Debian):
     ```bash
     sudo ufw default deny incoming
     sudo ufw default allow outgoing
     sudo ufw allow ssh
     sudo ufw enable
     ```

3. **Pastikan Database & Redis Terisolasi**
   - Port PostgreSQL (`5432`) dan Redis (`6379`) **wajib mendengarkan di `127.0.0.1`** (localhost) atau hanya di dalam Docker Network internal.
   - Jangan pernah melakukan *binding* ke `0.0.0.0`.

4. **Pengerasan Akses SSH**
   - Wajib gunakan **SSH Key**, jangan login dengan password biasa.
   - Di `/etc/ssh/sshd_config`:
     - `PasswordAuthentication no`
     - `PermitRootLogin no` (atau `prohibit-password`)
   - Pasang `fail2ban` (`sudo apt install fail2ban`) untuk menangkal brute force.

---

## Opsi Uji Coba di Laptop (Sebelum Sewa VPS)
Jika ingin mencoba alur ini sekarang tanpa menunggu VPS:
1. Unduh binary `cloudflared` untuk Windows/Mac/Linux.
2. Jalankan perintah:
   ```bash
   cloudflared tunnel run --token <TOKEN_DARI_FASE_1>
   ```
3. Jalankan backend Go di port 8080 laptop Anda.
4. Akses `https://api.domainpemira.ac.id` dari HP atau jaringan luar; request akan langsung tembus ke backend di laptop secara aman.
