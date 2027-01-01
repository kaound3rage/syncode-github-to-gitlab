# Prompt: Bangun "syncode"

Kamu adalah software engineer senior Go. Bangun **syncode**, web app self-hosted untuk memindahkan dan menyinkronkan repository dari GitHub ke GitLab (gitlab.com atau GitLab self-hosted milik perusahaan).

## Cara kerja kita
- Jelaskan rencana dan struktur folder dulu, lalu tunggu persetujuanku.
- Kerjakan per tahap. Setelah tiap tahap: jalankan `go vet ./...` dan `go test ./...`, jelaskan cara mencobanya, lalu berhenti.
- Jangan menambah fitur atau dependency di luar prompt ini tanpa bertanya.
- Kode harus sederhana dan mudah dibaca. Aku vibe coding, jadi jelaskan bagian yang penting.
- Jangan bilang sesuatu berhasil kalau belum kamu jalankan.

## Stack
- Go versi stabil terbaru, `net/http` standar untuk routing
- UI: `html/template` + HTMX + CSS biasa. Semua aset di-embed dengan `go:embed`, tanpa CDN dan tanpa Node.js
- Database: SQLite dengan `modernc.org/sqlite` (tanpa CGO)
- Git: panggil `git` CLI lewat `os/exec`
- Log: `log/slog`
- Hasil build: satu binary statis

## Fitur
1. **Setup awal:** kalau belum ada admin, cetak setup token sekali pakai di log. Halaman setup meminta token itu dan password baru.
2. **Login:** satu akun admin, sesi dengan cookie.
3. **Tambah repo:** nama, URL GitHub, token GitHub, URL GitLab, token GitLab, opsional file CA untuk GitLab internal. Username tidak diminta (pakai `oauth2`).
4. **Test koneksi:** cek akses baca ke sumber dan akses ke tujuan. Jelaskan bahwa hak tulis baru pasti teruji saat push.
5. **Migrate / Sync:** salin semua branch dan tag, tampilkan progres dan log.
6. **Riwayat:** status, waktu, durasi, dan log tiap job.
7. **Jadwal:** sync otomatis per repo (mati, tiap 1 jam, 6 jam, 24 jam).
8. **Kelola:** ubah dan hapus repo. Token lama tidak pernah ditampilkan lagi.

Project tujuan di GitLab sudah dibuat manual dan sebaiknya kosong.

## Aturan sync
- Satu arah: GitHub ke GitLab.
- Simpan mirror bare di folder data. Fetch hanya branch dan tag, dengan prune di sisi lokal.
- Push hanya `refs/heads/*:refs/heads/*` dan `refs/tags/*:refs/tags/*`, memakai `--atomic`.
- Jangan pakai `--mirror` atau `--force`, dan jangan hapus apa pun di GitLab.
- Kalau push ditolak (histori beda, tag berubah, branch terproteksi), tandai job gagal dan jelaskan penyebabnya.
- Satu repo hanya boleh punya satu job berjalan. Job punya timeout dan bisa dibatalkan.
- Saat aplikasi restart, job yang tertinggal berstatus "running" ditandai gagal.

## Keamanan (wajib)
- Token dienkripsi dengan AES-256-GCM, kunci dari `SYNCODE_SECRET_KEY`. Aplikasi menolak start kalau kunci kosong atau tidak valid.
- Password admin di-hash dengan argon2id.
- Token tidak boleh ada di URL, argumen proses, `.git/config`, atau log. Berikan lewat `GIT_ASKPASS` (binary syncode sendiri boleh jadi helper-nya) dan environment variable proses anak.
- Set `GIT_TERMINAL_PROMPT=0` dan matikan credential helper bawaan.
- Tanpa shell. Hanya URL `https://`, tolak URL yang berisi username atau password. Matikan redirect HTTP di Git dan normalkan URL dengan akhiran `.git`.
- Sensor token di semua output Git sebelum disimpan atau ditampilkan.
- Proteksi CSRF, cookie `HttpOnly` dan `SameSite`, `Secure` kalau HTTPS, pembatasan percobaan login.
- Verifikasi SSL tidak boleh dimatikan.

## Konfigurasi
- `SYNCODE_SECRET_KEY` (wajib)
- `SYNCODE_ADDR` (default `127.0.0.1:8080`; di Docker `0.0.0.0:8080`)
- `SYNCODE_DATA_DIR` (default `./data`)

## Instalasi 1: Docker
- `Dockerfile` multi-stage. Image akhir kecil, berisi `git` dan `ca-certificates`, jalan sebagai user non-root.
- `docker-compose.yml` dengan volume data, healthcheck `/healthz`, restart policy, dan port `127.0.0.1:8080:8080`.
- `.env.example` dan perintah membuat secret key.
- Publish image multi-arch (amd64, arm64) ke GHCR.

## Instalasi 2: curl
Perintah: `curl -fsSL https://raw.githubusercontent.com/GITHUB_OWNER/syncode/main/install.sh | sudo sh`

`install.sh` (POSIX sh) untuk Linux amd64 dan arm64 dengan systemd:
- Deteksi OS dan arsitektur, cek `git` terpasang.
- Download binary dari GitHub Releases dan **verifikasi checksum SHA-256**.
- Buat user sistem `syncode`, folder data, file env berizin 600, dan secret key acak.
- Pasang dan jalankan service systemd, lalu tampilkan URL dan cara melihat setup token.
- Aman dijalankan ulang untuk upgrade: **jangan pernah menimpa secret key atau data.**
- Sediakan `--version` dan `--uninstall` (data hanya dihapus kalau diminta eksplisit).
- Bungkus isi script dalam fungsi `main` supaya download yang terputus tidak dieksekusi sebagian.

## Release
GitHub Actions: test pada tiap push; saat tag `v*`, build binary, buat checksum, publish GitHub Release dan image GHCR.

## Tahapan
1. Kerangka project, config, database, setup admin, login.
2. CRUD repo, enkripsi token, test koneksi.
3. Mesin sync, log progres, riwayat.
4. Jadwal otomatis.
5. Docker.
6. `install.sh`, workflow release, README (instalasi, izin token, backup data dan secret key, reverse proxy HTTPS, akses lewat SSH tunnel).

## Izin token (tulis di UI dan README)
- GitHub: fine-grained token, `Contents: Read-only` (tambahkan `Workflows` hanya jika ternyata dibutuhkan).
- GitLab: `write_repository`. Project Access Token kalau tersedia.

## Test wajib
Pakai repo Git lokal sebagai fixture: migrasi pertama, sync ulang, histori berbeda (harus gagal tanpa merusak tujuan), dan token tidak muncul di log. Aturan hanya-https tetap berlaku di aplikasi; test memanggil mesin sync secara internal.

## Di luar cakupan versi 1
Sync dua arah, issue dan merge request, Git LFS (beri peringatan kalau repo memakainya), banyak user.
