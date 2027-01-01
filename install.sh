#!/bin/sh
# syncode installer untuk Linux (amd64/arm64) dengan systemd.
# Aman dijalankan ulang untuk upgrade: secret key dan data tidak pernah ditimpa.

REPO="${SYNCODE_REPO:-kaound3rage/syncode}"
SERVICE_NAME="syncode"
SERVICE_USER="syncode"
INSTALL_DIR="/opt/syncode"
BIN_DIR="/opt/syncode/bin"
BIN="$BIN_DIR/syncode"
DATA_DIR="/var/lib/syncode"
ENV_DIR="/etc/syncode"
ENV_FILE="/etc/syncode/syncode.env"
SERVICE_FILE="/etc/systemd/system/syncode.service"

TMP_DIR=""

cleanup() {
    if [ -n "${TMP_DIR:-}" ] && [ -d "$TMP_DIR" ]; then
        rm -rf "$TMP_DIR"
    fi
    if [ -n "${BIN:-}" ] && [ -f "${BIN}.new" ]; then
        rm -f "${BIN}.new"
    fi
}

usage() {
    cat <<'EOF'
Pemakaian: install.sh [opsi]

Opsi:
  (tanpa opsi)     Pasang atau upgrade syncode sebagai service systemd
  --version        Tampilkan versi syncode yang terpasang
  --uninstall      Hapus service dan binary (data serta secret key dipertahankan)
  --purge          Dengan --uninstall: hapus juga data, env/secret key, dan user
  -h, --help       Tampilkan bantuan ini

Contoh upgrade:
  curl -fsSL https://raw.githubusercontent.com/kaound3rage/syncode/main/install.sh | sudo sh
EOF
}

show_version() {
    if [ -x "$BIN" ]; then
        "$BIN" --version
    else
        echo "syncode belum terpasang" >&2
        exit 1
    fi
}

fetch_file() {
    url="$1"
    out="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --proto '=https' --tlsv1.2 -o "$out" "$url"
    elif command -v wget >/dev/null 2>&1; then
        wget -q -O "$out" "$url"
    else
        echo "Error: curl atau wget wajib tersedia." >&2
        exit 1
    fi
}

sha256_of() {
    file="$1"
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$file" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$file" | awk '{print $1}'
    else
        echo "Error: sha256sum atau shasum wajib tersedia untuk verifikasi checksum." >&2
        exit 1
    fi
}

require_root() {
    if [ "$(id -u)" -ne 0 ]; then
        echo "Error: jalankan sebagai root (gunakan sudo)." >&2
        exit 1
    fi
}

ensure_user() {
    if ! grep -q "^${SERVICE_USER}:" /etc/group 2>/dev/null; then
        if command -v groupadd >/dev/null 2>&1; then
            groupadd --system "$SERVICE_USER" 2>/dev/null || groupadd -r "$SERVICE_USER"
        fi
    fi
    if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then
        nologin="/usr/sbin/nologin"
        if [ ! -x "$nologin" ]; then
            if [ -x /bin/false ]; then
                nologin="/bin/false"
            else
                nologin="$(command -v nologin || echo /bin/false)"
            fi
        fi
        if command -v useradd >/dev/null 2>&1; then
            useradd --system --gid "$SERVICE_USER" --home-dir "$DATA_DIR" --shell "$nologin" --no-create-home "$SERVICE_USER" 2>/dev/null \
                || useradd -r -g "$SERVICE_USER" -d "$DATA_DIR" -s "$nologin" -M "$SERVICE_USER"
        else
            echo "Error: useradd tidak ditemukan; buat user sistem '${SERVICE_USER}' secara manual." >&2
            exit 1
        fi
    fi
}

uninstall_syncode() {
    require_root
    echo "Menghentikan dan menghapus service ${SERVICE_NAME}..."
    if command -v systemctl >/dev/null 2>&1; then
        systemctl disable --now "$SERVICE_NAME" >/dev/null 2>&1 || true
    fi
    rm -f "$SERVICE_FILE"
    if command -v systemctl >/dev/null 2>&1; then
        systemctl daemon-reload >/dev/null 2>&1 || true
    fi
    rm -f "$BIN" "${BIN}.new"
    rmdir "$BIN_DIR" "$INSTALL_DIR" 2>/dev/null || true
    if [ "$PURGE" -eq 1 ]; then
        echo "Menghapus data, env/secret key, dan user ${SERVICE_USER}..."
        rm -rf "$DATA_DIR" "$ENV_DIR"
        if id -u "$SERVICE_USER" >/dev/null 2>&1; then
            userdel "$SERVICE_USER" >/dev/null 2>&1 || true
        fi
        if grep -q "^${SERVICE_USER}:" /etc/group 2>/dev/null; then
            groupdel "$SERVICE_USER" >/dev/null 2>&1 || true
        fi
        echo "syncode dihapus sepenuhnya."
    else
        echo "Service dan binary dihapus. Data di ${DATA_DIR} dan secret key di ${ENV_FILE} dipertahankan."
        echo "Untuk menghapus semuanya juga, jalankan: install.sh --uninstall --purge"
    fi
}

main() {
    set -eu
    MODE="install"
    PURGE=0

    while [ "$#" -gt 0 ]; do
        case "$1" in
            --version)
                show_version
                exit 0
                ;;
            --uninstall)
                MODE="uninstall"
                ;;
            --purge)
                PURGE=1
                ;;
            -h|--help)
                usage
                exit 0
                ;;
            *)
                echo "Error: opsi tidak dikenal: $1" >&2
                usage >&2
                exit 2
                ;;
        esac
        shift
    done

    if [ "$MODE" = "uninstall" ]; then
        uninstall_syncode
        exit 0
    fi
    if [ "$PURGE" -eq 1 ]; then
        echo "Error: --purge hanya bisa dipakai bersama --uninstall." >&2
        exit 2
    fi

    require_root

    os_name="$(uname -s)"
    if [ "$os_name" != "Linux" ]; then
        echo "Error: hanya Linux yang didukung (terdeteksi: ${os_name})." >&2
        exit 1
    fi
    arch_raw="$(uname -m)"
    case "$arch_raw" in
        x86_64|amd64)
            ARCH="amd64"
            ;;
        aarch64|arm64)
            ARCH="arm64"
            ;;
        *)
            echo "Error: arsitektur tidak didukung: ${arch_raw} (hanya amd64 dan arm64)." >&2
            exit 1
            ;;
    esac

    if ! command -v git >/dev/null 2>&1; then
        echo "Error: git belum terpasang. Pasang git terlebih dahulu, lalu ulangi." >&2
        exit 1
    fi
    if ! command -v systemctl >/dev/null 2>&1; then
        echo "Error: systemd (systemctl) tidak ditemukan. Gunakan Docker sebagai alternatif." >&2
        exit 1
    fi

    TMP_DIR="$(mktemp -d)"
    trap cleanup EXIT HUP INT TERM

    asset="syncode-linux-${ARCH}"
    base_url="https://github.com/${REPO}/releases/latest/download"

    echo "Mengunduh ${asset} dari rilis terbaru ${REPO}..."
    fetch_file "${base_url}/${asset}" "${TMP_DIR}/${asset}"
    fetch_file "${base_url}/syncode-checksums.txt" "${TMP_DIR}/syncode-checksums.txt"

    expected="$(awk -v f="$asset" '{ n=$2; gsub(/^\*/, "", n); sub(/^\.\//, "", n); if (n == f) { print $1; exit } }' "${TMP_DIR}/syncode-checksums.txt")"
    if [ -z "$expected" ]; then
        echo "Error: checksum untuk ${asset} tidak ditemukan di syncode-checksums.txt." >&2
        exit 1
    fi
    actual="$(sha256_of "${TMP_DIR}/${asset}")"
    if [ "$expected" != "$actual" ]; then
        echo "Error: verifikasi checksum SHA-256 gagal untuk ${asset}." >&2
        echo "  diharapkan: ${expected}" >&2
        echo "  didapat:    ${actual}" >&2
        exit 1
    fi
    echo "Checksum SHA-256 terverifikasi."

    ensure_user
    install -d -m 755 "$INSTALL_DIR" "$BIN_DIR"
    if [ ! -d "$DATA_DIR" ]; then
        install -d -m 750 -o "$SERVICE_USER" -g "$SERVICE_USER" "$DATA_DIR"
    else
        chown "$SERVICE_USER:$SERVICE_USER" "$DATA_DIR"
    fi
    install -d -m 755 "$ENV_DIR"

    if [ ! -f "$ENV_FILE" ]; then
        if command -v openssl >/dev/null 2>&1; then
            secret_key="$(openssl rand -base64 32)"
        else
            secret_key="$(head -c 32 /dev/urandom | base64 | tr -d '\n')"
        fi
        (
            umask 077
            cat > "$ENV_FILE" <<EOF
SYNCODE_SECRET_KEY=${secret_key}
SYNCODE_ADDR=127.0.0.1:8080
SYNCODE_DATA_DIR=${DATA_DIR}
EOF
        )
        chown root:root "$ENV_FILE"
        chmod 600 "$ENV_FILE"
        echo "Secret key baru dibuat di ${ENV_FILE} (izin 600)."
    else
        chmod 600 "$ENV_FILE"
        echo "Env ${ENV_FILE} sudah ada; secret key dan konfigurasi dipertahankan."
    fi

    install -m 755 "${TMP_DIR}/${asset}" "${BIN}.new"
    mv -f "${BIN}.new" "$BIN"

    cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=syncode - sinkronisasi repositori GitHub ke GitLab
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_USER}
WorkingDirectory=${DATA_DIR}
EnvironmentFile=${ENV_FILE}
ExecStart=${BIN}
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=${DATA_DIR}

[Install]
WantedBy=multi-user.target
EOF

    systemctl daemon-reload
    systemctl enable "$SERVICE_NAME" >/dev/null 2>&1 || true
    systemctl restart "$SERVICE_NAME"

    echo ""
    echo "syncode terpasang dan berjalan."
    echo "URL lokal : http://127.0.0.1:8080"
    echo "Data      : ${DATA_DIR}"
    echo "Env       : ${ENV_FILE}"
    echo ""
    echo "Lihat setup token (hanya muncul saat /setup pertama kali):"
    echo "  journalctl -u ${SERVICE_NAME} -n 50 --no-pager | grep -i 'setup_token'"
    echo "Atau buka /setup di browser lalu masukkan token dari log."
    echo "Akses dari komputer lain dengan SSH tunnel:"
    echo "  ssh -L 8080:127.0.0.1:8080 user@server-ini"
}

main "$@"
