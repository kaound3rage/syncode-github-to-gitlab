# syncode

Web app self-hosted untuk memindahkan dan menyinkronkan repository satu arah antara **GitHub dan GitLab** (gitlab.com maupun GitLab self-hosted). Satu binary Go statis, database SQLite, dan UI HTMX yang semua asetnya di-embed.

- Arah per repo bisa dipilih: **GitHub → GitLab** atau **GitLab → GitHub**, semua branch dan tag. Satu repo hanya punya satu arah aktif.
- Token GitHub dan GitLab disimpan terenkripsi (AES-256-GCM) dengan kunci dari `SYNCODE_SECRET_KEY`.
- Satu akun admin dengan password argon2id dan sesi cookie.
- Riwayat job lengkap (status, waktu, durasi, log), batalkan job, timeout, dan jadwal otomatis per repo (mati / 1 jam / 6 jam / 24 jam).
- Satu repo hanya boleh punya satu job berjalan. Job yang tertinggal `running` saat restart ditandai gagal.
- Folder data berisi bare mirror per repo; repo/project tujuan di GitHub atau GitLab dibuat manual dan sebaiknya kosong.

## Keamanan singkat

- Hanya URL `https://` tanpa username/password; URL dinormalkan dengan akhiran `.git`.
- Token tidak pernah masuk URL, argumen proses, `.git/config`, atau log. Token diberikan ke Git lewat binary `syncode` sebagai `GIT_ASKPASS` dan environment variabel proses anak; output Git disensor sebelum disimpan/ditampilkan.
- `GIT_TERMINAL_PROMPT=0`, credential helper dimatikan, redirect HTTP Git dimatikan, dan verifikasi SSL tetap aktif. Untuk GitLab internal gunakan sertifikat CA pada form repo; CA berlaku di sisi GitLab baik saat GitLab menjadi sumber maupun tujuan.
- Proteksi CSRF, cookie `HttpOnly` + `SameSite=Lax`, cookie `Secure` otomatis saat HTTPS (termasuk via reverse proxy dengan `X-Forwarded-Proto: https`), dan pembatasan percobaan login.

## Prasyarat

- **Docker**: Docker Engine + Docker Compose.
- **Instalasi curl**: Linux dengan systemd, `git`, `curl` atau `wget`, dan akses root.
- **Build manual**: Go stabil terbaru dan `git`.

## Instalasi 1: Docker

1. Buat file `.env` dari contoh:

   ```sh
   cp .env.example .env
   openssl rand -base64 32
   ```

   Salin hasilnya ke `SYNCODE_SECRET_KEY` di `.env`. **Jangan ganti kunci ini setelah ada token tersimpan** — token terenkripsi tidak bisa didekripsi dengan kunci lain.

2. Jalankan:

   ```sh
   docker compose up -d
   ```

   Compose memakai image `ghcr.io/kaound3rage/syncode:latest` (bisa ditimpa lewat `SYNCODE_IMAGE`) dan juga bisa build lokal dari source. Volume `syncode-data` menyimpan database dan mirror; port hanya dibuka di `127.0.0.1:8080` dan healthcheck memakai `/healthz`.

3. Lihat setup token di log:

   ```sh
   docker compose logs syncode | grep -i setup_token
   ```

4. Buka `http://127.0.0.1:8080/setup`, masukkan token sekali pakai tersebut, lalu buat password admin (minimal 10 karakter).

Image multi-arch (`linux/amd64` dan `linux/arm64`) dipublikasikan ke GHCR saat tag `v*` dirilis.

## Instalasi 2: curl + systemd

```sh
curl -fsSL https://raw.githubusercontent.com/kaound3rage/syncode/main/install.sh | sudo sh
```

Atau unduh `install.sh` lalu jalankan dengan `sudo sh install.sh`. Script akan:

- Mendeteksi Linux amd64/arm64 dan memastikan `git` serta systemd tersedia.
- Mengunduh binary dari GitHub Releases dan memverifikasi checksum SHA-256 dari `syncode-checksums.txt`.
- Membuat user sistem `syncode`, data di `/var/lib/syncode`, env di `/etc/syncode/syncode.env` (izin 600), dan secret key acak 32 byte.
- Memasang binary di `/opt/syncode/bin/syncode`, membuat service systemd `syncode`, mengaktifkan dan menjalankannya.
- Menampilkan URL dan cara melihat setup token.

Lihat setup token:

```sh
journalctl -u syncode -n 50 --no-pager | grep -i 'setup_token'
```

Lalu buka `http://127.0.0.1:8080/setup`.

Perintah lain:

```sh
sudo sh install.sh --version      # tampilkan versi yang terpasang
sudo sh install.sh --uninstall    # hapus service + binary; data & secret key dipertahankan
sudo sh install.sh --uninstall --purge  # hapus juga data, env/secret key, dan user
```

Upgrade cukup jalankan ulang perintah `curl ... | sudo sh`. Script tidak pernah menimpa secret key atau data yang sudah ada.

## Konfigurasi

| Variabel | Wajib | Default | Keterangan |
| --- | --- | --- | --- |
| `SYNCODE_SECRET_KEY` | ya | — | Kunci base64 32 byte untuk AES-256-GCM. Aplikasi menolak start bila kosong/tidak valid. |
| `SYNCODE_ADDR` | tidak | `127.0.0.1:8080` | Alamat listen. Di Docker gunakan `0.0.0.0:8080`. |
| `SYNCODE_DATA_DIR` | tidak | `./data` | Folder database SQLite dan mirror bare. |

Membuat kunci:

```sh
openssl rand -base64 32
```

## Pemakaian

1. **Setup admin** — buka `/setup` dan masukkan setup token dari log.
2. **Login** — satu akun admin.
3. **Tambah repo** — pilih arah **GitHub ke GitLab** atau **GitLab ke GitHub**, lalu isi nama, URL GitHub, token GitHub, URL GitLab, token GitLab, dan opsional file CA untuk GitLab internal. Label sumber/tujuan dan petunjuk izin token mengikuti arah. Username Git memakai `oauth2`.
4. **Test koneksi** — memeriksa akses baca ke sumber dan tujuan sesuai arah. Hak tulis ke tujuan baru benar-benar teruji saat push pertama; kegagalan push akan dijelaskan di log job.
5. **Migrate / Sync** — klik sync untuk menyalin semua branch dan tag dari sumber ke tujuan; progres serta log tampil live.
6. **Jadwal** — pilih mati, tiap 1 jam, 6 jam, atau 24 jam di form edit repo.
7. **Riwayat** — buka detail repo untuk melihat job beserta status, waktu, durasi, dan log. Job yang sedang berjalan bisa dibatalkan.
8. **Kelola** — ubah atau hapus repo. Token lama tidak pernah ditampilkan lagi; kosongkan field token saat edit jika tidak ingin menggantinya. Mengubah arah repo akan memulai mirror sumber yang baru dan ditolak selama masih ada job berjalan.

Database lama yang belum punya kolom `direction` otomatis dimigrasikan saat aplikasi start; semua repo lama dianggap **GitHub → GitLab**.

## Arah dan izin token

Setiap repo memilih satu arah dan petunjuk di form mengikuti perannya:

- **GitHub sebagai sumber (GitHub → GitLab)**: fine-grained personal access token dengan **Contents: Read-only**. Tambahkan **Workflows** hanya jika dibutuhkan oleh repo yang punya file workflow.
- **GitHub sebagai tujuan (GitLab → GitHub)**: token dengan **Contents: Read and write**. Tambahkan izin **Workflows** jika repo sumber punya file di `.github/workflows`; tanpa itu GitHub menolak push ke file workflow. Perhatikan juga batas file 100 MB dan **secret push protection** GitHub.
- **GitLab sebagai sumber (GitLab → GitHub)**: token dengan scope **read_repository** (atau read API yang sesuai). **Project Access Token** disarankan bila tersedia.
- **GitLab sebagai tujuan (GitHub → GitLab)**: token dengan scope **write_repository**. **Project Access Token** disarankan bila tersedia di project tujuan.
- **CA GitLab**: file CA opsional untuk GitLab self-hosted dengan sertifikat internal, digunakan baik saat GitLab menjadi sumber maupun tujuan.

## Aturan sync

- Mirror bare disimpan di folder data. Fetch hanya branch dan tag (`refs/heads/*`, `refs/tags/*`) dengan prune lokal.
- Push hanya `refs/heads/*:refs/heads/*` dan `refs/tags/*:refs/tags/*` dengan `--atomic`.
- Tidak ada `--mirror`, tidak ada `--force`, dan tidak ada penghapusan apa pun di tujuan (GitHub maupun GitLab).
- Jika push ditolak (histori berbeda, tag berubah, branch/tag terproteksi, hook, atau autentikasi), job ditandai gagal dengan penjelasan penyebabnya dan perubahan di tujuan dibatalkan secara atomik.
- Push ke GitHub yang ditolak karena file lebih dari 100 MB, token kurang izin Workflows, secret push protection, atau ruleset/protection mendapat pesan penyebab yang spesifik di log job.
- Job punya timeout dan satu repo hanya bisa menjalankan satu job pada satu waktu.
- Repo yang memakai Git LFS akan memunculkan peringatan di log (LFS di luar cakupan versi ini).

## Backup dan restore

Data penting ada di dua tempat:

1. **Folder data** — database SQLite (admin, repo, riwayat job) dan mirror bare.
2. **Secret key** — `SYNCODE_SECRET_KEY` di `/etc/syncode/syncode.env` (systemd) atau `.env` (Docker).

Keduanya harus dibackup bersama. Tanpa secret key yang sama, token yang tersimpan tidak bisa didekripsi dan repo harus diisi ulang tokennya.

**Instalasi systemd** (hentikan service dulu agar backup SQLite konsisten):

```sh
sudo systemctl stop syncode
sudo tar -czf /root/syncode-backup-$(date +%F).tar.gz /var/lib/syncode /etc/syncode/syncode.env
sudo systemctl start syncode
```

Restore: pasang kembali `/var/lib/syncode` dan `/etc/syncode/syncode.env` dengan secret key yang sama, lalu jalankan `sudo systemctl restart syncode`.

**Docker**:

```sh
docker compose stop syncode
docker run --rm -v syncode-data:/data -v "$PWD":/backup alpine \
  tar -czf /backup/syncode-data-$(date +%F).tar.gz -C /data .
docker compose start syncode
```

Simpan `.env` (secret key) di tempat aman terpisah dari file backup data. Restore volume dengan `tar -xzf` ke volume yang sama, lalu jalankan ulang compose.

## Reverse proxy HTTPS

Aplikasi default hanya listen di `127.0.0.1`. Untuk akses HTTPS, taruh di belakang reverse proxy dan teruskan `X-Forwarded-Proto: https` agar cookie sesi otomatis memakai flag `Secure`.

Contoh **Nginx**:

```nginx
server {
    listen 443 ssl;
    server_name syncode.example.com;

    ssl_certificate     /etc/letsencrypt/live/syncode.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/syncode.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

Contoh **Caddy**:

```caddy
syncode.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

Jangan buka port aplikasi langsung ke internet. `SYNCODE_ADDR` tetap `127.0.0.1:8080` dan biarkan reverse proxy yang menangani TLS.

## Akses lewat SSH tunnel

Jika tidak ingin memasang reverse proxy, buka dari komputer lain lewat tunnel:

```sh
ssh -L 8080:127.0.0.1:8080 user@server-anda
```

Biarkan SSH tetap terhubung, lalu buka `http://127.0.0.1:8080` di browser komputer lokal. Jalur ini terenkripsi oleh SSH.

## Development

```sh
go run .                 # butuh SYNCODE_SECRET_KEY
go vet ./...
go test ./...
go build -trimpath -ldflags "-s -w -X main.version=dev" -o syncode .
```

Test memakai repo Git lokal sebagai fixture untuk kedua arah (migrasi pertama, sync ulang, histori berbeda tanpa merusak tujuan, migrasi database lama, pesan penolakan GitHub, dan token tidak muncul di log). Aturan hanya-https tetap berlaku di aplikasi; test memanggil mesin sync secara internal.

Versi Bash lama tersedia di [`bash-version/`](bash-version/README.md).
