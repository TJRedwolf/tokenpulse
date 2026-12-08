#!/usr/bin/env bash
set -euo pipefail

REPO="TJRedwolf/tokenpulse"
BINARY_NAME="tokenpulse-agent"

HUB_URL=""
DEVICE_TOKEN=""
DEVICE_NAME=""
VERSION="latest"

usage() {
  cat <<EOF
Usage: install.sh --url <hub_url> --token <device_token> [--name <device_name>] [--version <tag>]

Options:
  --url       TokenPulse Hub URL (required, e.g. https://tokens.example.com)
  --token     Device Bearer token from Hub UI (required)
  --name      Display name for this device (default: hostname)
  --version   Release tag to install (default: latest)
  -h, --help  Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --url)
      HUB_URL="${2:-}"
      shift 2
      ;;
    --token)
      DEVICE_TOKEN="${2:-}"
      shift 2
      ;;
    --name)
      DEVICE_NAME="${2:-}"
      shift 2
      ;;
    --version)
      VERSION="${2:-}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Error: unknown option '$1'" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [[ -z "$HUB_URL" || -z "$DEVICE_TOKEN" ]]; then
  echo "Error: --url and --token are required." >&2
  usage >&2
  exit 1
fi

if [[ -z "$DEVICE_NAME" ]]; then
  DEVICE_NAME="$(hostname 2>/dev/null || echo 'tokenpulse-device')"
fi

detect_os() {
  local uname_s
  uname_s="$(uname -s | tr '[:upper:]' '[:lower:]')"
  case "$uname_s" in
    linux) echo "linux" ;;
    darwin) echo "darwin" ;;
    *)
      echo "Error: unsupported OS '$uname_s' (supported: linux, darwin)" >&2
      exit 1
      ;;
  esac
}

detect_arch() {
  local uname_m
  uname_m="$(uname -m)"
  case "$uname_m" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *)
      echo "Error: unsupported architecture '$uname_m' (supported: amd64, arm64)" >&2
      exit 1
      ;;
  esac
}

HUB_URL="${HUB_URL%/}"
OS="$(detect_os)"
ARCH="$(detect_arch)"
ARCHIVE="${BINARY_NAME}_${OS}_${ARCH}.tar.gz"

if [[ "$VERSION" == "latest" ]]; then
  BASE_URL="https://github.com/${REPO}/releases/latest/download"
else
  if [[ "$VERSION" != v* ]]; then
    VERSION="v${VERSION}"
  fi
  BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "Downloading ${BINARY_NAME} (${OS}/${ARCH}, version: ${VERSION})..."
DOWNLOAD_BASE=""
if [[ "$VERSION" == "latest" ]] && curl -fsSL "${HUB_URL}/downloads/${ARCHIVE}" -o "${TMP_DIR}/${ARCHIVE}" 2>/dev/null; then
  DOWNLOAD_BASE="${HUB_URL}/downloads"
else
  curl -fsSL "${BASE_URL}/${ARCHIVE}" -o "${TMP_DIR}/${ARCHIVE}"
  DOWNLOAD_BASE="${BASE_URL}"
fi

# Verify checksum if checksums.txt is available
if curl -fsSL "${DOWNLOAD_BASE}/checksums.txt" -o "${TMP_DIR}/checksums.txt" 2>/dev/null; then
  EXPECTED_HASH="$(grep -E "[[:space:]]${ARCHIVE}\$" "${TMP_DIR}/checksums.txt" | awk '{print $1}' || true)"
  if [[ -n "$EXPECTED_HASH" ]]; then
    if command -v sha256sum >/dev/null 2>&1; then
      ACTUAL_HASH="$(sha256sum "${TMP_DIR}/${ARCHIVE}" | awk '{print $1}')"
    elif command -v shasum >/dev/null 2>&1; then
      ACTUAL_HASH="$(shasum -a 256 "${TMP_DIR}/${ARCHIVE}" | awk '{print $1}')"
    else
      ACTUAL_HASH=""
    fi

    if [[ -n "$ACTUAL_HASH" ]]; then
      if [[ "$ACTUAL_HASH" != "$EXPECTED_HASH" ]]; then
        echo "Error: checksum mismatch for ${ARCHIVE}" >&2
        echo "  expected: ${EXPECTED_HASH}" >&2
        echo "  actual:   ${ACTUAL_HASH}" >&2
        exit 1
      fi
      echo "Checksum verified."
    fi
  fi
fi

tar -xzf "${TMP_DIR}/${ARCHIVE}" -C "${TMP_DIR}"

if [[ ! -f "${TMP_DIR}/${BINARY_NAME}" ]]; then
  echo "Error: '${BINARY_NAME}' binary not found in archive." >&2
  exit 1
fi
chmod +x "${TMP_DIR}/${BINARY_NAME}"

INSTALL_DIR=""
if [[ -w "/usr/local/bin" ]]; then
  INSTALL_DIR="/usr/local/bin"
  mv "${TMP_DIR}/${BINARY_NAME}" "${INSTALL_DIR}/${BINARY_NAME}"
elif [[ "$(id -u)" -eq 0 ]]; then
  INSTALL_DIR="/usr/local/bin"
  mkdir -p "$INSTALL_DIR"
  mv "${TMP_DIR}/${BINARY_NAME}" "${INSTALL_DIR}/${BINARY_NAME}"
else
  INSTALL_DIR="${HOME}/.local/bin"
  mkdir -p "$INSTALL_DIR"
  mv "${TMP_DIR}/${BINARY_NAME}" "${INSTALL_DIR}/${BINARY_NAME}"
fi

BIN_PATH="${INSTALL_DIR}/${BINARY_NAME}"
echo "Installed binary to ${BIN_PATH}"

# Write config with 0600 permissions
CONFIG_DIR="${HOME}/.config/tokenpulse"
CONFIG_FILE="${CONFIG_DIR}/config.yaml"
mkdir -p "$CONFIG_DIR"
chmod 700 "$CONFIG_DIR"

cat > "$CONFIG_FILE" <<EOF
hub_url: "${HUB_URL}"
device_token: "${DEVICE_TOKEN}"
device_name: "${DEVICE_NAME}"
EOF
chmod 600 "$CONFIG_FILE"
echo "Wrote configuration to ${CONFIG_FILE} (0600)"

# Register background service
if [[ "$OS" == "linux" ]]; then
  if [[ "$(id -u)" -eq 0 ]] && command -v systemctl >/dev/null 2>&1; then
    SERVICE_FILE="/etc/systemd/system/tokenpulse-agent.service"
    cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=TokenPulse Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${BIN_PATH} run --config ${CONFIG_FILE}
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable --now tokenpulse-agent.service
    echo "Registered and started system service: tokenpulse-agent.service"
  elif command -v systemctl >/dev/null 2>&1 && systemctl --user status >/dev/null 2>&1; then
    USER_UNIT_DIR="${HOME}/.config/systemd/user"
    mkdir -p "$USER_UNIT_DIR"
    SERVICE_FILE="${USER_UNIT_DIR}/tokenpulse-agent.service"
    cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=TokenPulse Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${BIN_PATH} run --config ${CONFIG_FILE}
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
EOF
    systemctl --user daemon-reload
    systemctl --user enable --now tokenpulse-agent.service
    echo "Registered and started user service: tokenpulse-agent.service"
  else
    echo "Warning: systemd not available; run manually with: ${BIN_PATH} run --config ${CONFIG_FILE}"
  fi
elif [[ "$OS" == "darwin" ]]; then
  LAUNCH_AGENTS_DIR="${HOME}/Library/LaunchAgents"
  PLIST_FILE="${LAUNCH_AGENTS_DIR}/com.tjredwolf.tokenpulse-agent.plist"
  LOG_DIR="${HOME}/Library/Logs/tokenpulse"
  mkdir -p "$LAUNCH_AGENTS_DIR" "$LOG_DIR"

  cat > "$PLIST_FILE" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.tjredwolf.tokenpulse-agent</string>
  <key>ProgramArguments</key>
  <array>
    <string>${BIN_PATH}</string>
    <string>run</string>
    <string>--config</string>
    <string>${CONFIG_FILE}</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>${LOG_DIR}/agent.log</string>
  <key>StandardErrorPath</key>
  <string>${LOG_DIR}/agent.err.log</string>
</dict>
</plist>
EOF

  launchctl unload "$PLIST_FILE" >/dev/null 2>&1 || true
  launchctl load -w "$PLIST_FILE"
  echo "Registered and started launchd agent: ${PLIST_FILE}"
fi

echo "TokenPulse Agent installation complete."
