#!/usr/bin/env bash
set -euo pipefail

REPO="TJRedwolf/tokenpulse"
BINARY_NAME="tokenpulse-agent"

HUB_URL=""
DEVICE_TOKEN=""
DEVICE_NAME=""
VERSION="latest"
SKIP_CHECKSUM="false"

usage() {
  cat <<EOF
Usage: install.sh --url <hub_url> --token <device_token> [--name <device_name>] [--version <tag>] [--skip-checksum]

Options:
  --url            TokenPulse Hub URL (required, e.g. https://tokens.example.com)
  --token          Device Bearer token from Hub UI (required)
  --name           Display name for this device (default: hostname)
  --version        Release tag to install (default: latest)
  --skip-checksum  Skip SHA-256 verification (not recommended)
  -h, --help       Show this help message
EOF
}

require_arg() {
  if [[ $1 -lt 2 ]]; then
    echo "Error: $2 requires a value" >&2
    usage >&2
    exit 1
  fi
}

yaml_escape() {
  local val="$1"
  if [[ "$val" =~ [[:cntrl:]] ]]; then
    echo "Error: configuration value contains control characters or newlines." >&2
    exit 1
  fi
  val="${val//\\/\\\\}"
  val="${val//\"/\\\"}"
  printf '%s' "$val"
}

xml_escape() {
  local val="$1"
  val="${val//&/&amp;}"
  val="${val//</&lt;}"
  val="${val//>/&gt;}"
  val="${val//\"/&quot;}"
  val="${val//\'/&apos;}"
  printf '%s' "$val"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --url)
      require_arg $# "$1"
      HUB_URL="$2"
      shift 2
      ;;
    --token)
      require_arg $# "$1"
      DEVICE_TOKEN="$2"
      shift 2
      ;;
    --name)
      require_arg $# "$1"
      DEVICE_NAME="$2"
      shift 2
      ;;
    --version)
      require_arg $# "$1"
      VERSION="$2"
      shift 2
      ;;
    --skip-checksum)
      SKIP_CHECKSUM="true"
      shift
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

# Verify SHA-256 checksum (fail-closed unless --skip-checksum is passed)
if [[ "$SKIP_CHECKSUM" == "true" ]]; then
  echo "Warning: skipping SHA-256 checksum verification (--skip-checksum)." >&2
else
  if ! curl -fsSL "${DOWNLOAD_BASE}/checksums.txt" -o "${TMP_DIR}/checksums.txt" 2>/dev/null; then
    echo "Error: failed to download checksums.txt from ${DOWNLOAD_BASE}. Pass --skip-checksum only in trusted offline environments." >&2
    exit 1
  fi
  EXPECTED_HASH="$(awk -v f="${ARCHIVE}" '$2 == f || $2 == "*" f { print tolower($1); exit }' "${TMP_DIR}/checksums.txt")"
  if [[ -z "$EXPECTED_HASH" ]] || ! [[ "$EXPECTED_HASH" =~ ^[0-9a-f]{64}$ ]]; then
    echo "Error: valid SHA-256 checksum entry for ${ARCHIVE} not found in checksums.txt." >&2
    exit 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    ACTUAL_HASH="$(sha256sum "${TMP_DIR}/${ARCHIVE}" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    ACTUAL_HASH="$(shasum -a 256 "${TMP_DIR}/${ARCHIVE}" | awk '{print $1}')"
  else
    echo "Error: neither sha256sum nor shasum is installed to verify ${ARCHIVE}. Pass --skip-checksum to bypass." >&2
    exit 1
  fi

  if [[ "$ACTUAL_HASH" != "$EXPECTED_HASH" ]]; then
    echo "Error: checksum mismatch for ${ARCHIVE}" >&2
    echo "  expected: ${EXPECTED_HASH}" >&2
    echo "  actual:   ${ACTUAL_HASH}" >&2
    exit 1
  fi
  echo "Checksum verified."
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
elif [[ "$(id -u)" -eq 0 ]]; then
  INSTALL_DIR="/usr/local/bin"
  mkdir -p "$INSTALL_DIR"
else
  INSTALL_DIR="${HOME}/.local/bin"
  mkdir -p "$INSTALL_DIR"
fi

BIN_PATH="${INSTALL_DIR}/${BINARY_NAME}"
STAGE_PATH="${INSTALL_DIR}/.${BINARY_NAME}.tmp.$$"
cp "${TMP_DIR}/${BINARY_NAME}" "$STAGE_PATH"
chmod 0755 "$STAGE_PATH"
mv -f "$STAGE_PATH" "$BIN_PATH"
echo "Installed binary to ${BIN_PATH}"

TARGET_USER=""
TARGET_GROUP=""
TARGET_HOME="$HOME"
if [[ "$(id -u)" -eq 0 ]] && [[ -n "${SUDO_USER:-}" ]] && [[ "${SUDO_USER}" != "root" ]]; then
  TARGET_USER="$SUDO_USER"
  TARGET_GROUP="$(id -gn "$TARGET_USER" 2>/dev/null || echo "$TARGET_USER")"
  SUDO_HOME="$(eval echo "~${TARGET_USER}" 2>/dev/null || true)"
  if [[ -n "$SUDO_HOME" ]] && [[ -d "$SUDO_HOME" ]]; then
    TARGET_HOME="$SUDO_HOME"
  fi
fi

# Write config with 0600 permissions without umask race window
CONFIG_DIR="${TARGET_HOME}/.config/tokenpulse"
CONFIG_FILE="${CONFIG_DIR}/config.yaml"
mkdir -p "$CONFIG_DIR"
chmod 700 "$CONFIG_DIR"

YAML_URL="$(yaml_escape "$HUB_URL")"
YAML_TOKEN="$(yaml_escape "$DEVICE_TOKEN")"
YAML_NAME="$(yaml_escape "$DEVICE_NAME")"

(
  umask 077
  cat > "$CONFIG_FILE" <<EOF
url: "${YAML_URL}"
token: "${YAML_TOKEN}"
name: "${YAML_NAME}"
EOF
)
chmod 600 "$CONFIG_FILE"
if [[ -n "$TARGET_USER" ]]; then
  chown -R "${TARGET_USER}:${TARGET_GROUP}" "$CONFIG_DIR"
fi
echo "Wrote configuration to ${CONFIG_FILE} (0600)"

# Register background service
if [[ "$OS" == "linux" ]]; then
  if [[ "$(id -u)" -eq 0 ]] && command -v systemctl >/dev/null 2>&1; then
    STATE_DIR="${TARGET_HOME}/.local/state/tokenpulse"
    mkdir -p "$STATE_DIR"
    chmod 700 "$STATE_DIR"
    if [[ -n "$TARGET_USER" ]]; then
      chown -R "${TARGET_USER}:${TARGET_GROUP}" "$STATE_DIR"
    fi
    SERVICE_FILE="/etc/systemd/system/tokenpulse-agent.service"
    USER_LINE=""
    GROUP_LINE=""
    if [[ -n "$TARGET_USER" ]]; then
      USER_LINE="User=${TARGET_USER}"
      GROUP_LINE="Group=${TARGET_GROUP}"
    fi
    cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=TokenPulse Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
${USER_LINE}
${GROUP_LINE}
ExecStart="${BIN_PATH}" run --config "${CONFIG_FILE}"
Restart=always
RestartSec=5
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ReadWritePaths="${CONFIG_DIR}" "${STATE_DIR}" "${INSTALL_DIR}"

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable tokenpulse-agent.service
    systemctl restart tokenpulse-agent.service
    echo "Registered and started system service: tokenpulse-agent.service"
  elif command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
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
ExecStart="${BIN_PATH}" run --config "${CONFIG_FILE}"
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
EOF
    systemctl --user daemon-reload
    systemctl --user enable tokenpulse-agent.service
    systemctl --user restart tokenpulse-agent.service
    echo "Registered and started user service: tokenpulse-agent.service"
  else
    echo "Warning: systemd not available; run manually with: \"${BIN_PATH}\" run --config \"${CONFIG_FILE}\""
  fi
elif [[ "$OS" == "darwin" ]]; then
  LAUNCH_AGENTS_DIR="${HOME}/Library/LaunchAgents"
  PLIST_FILE="${LAUNCH_AGENTS_DIR}/com.tjredwolf.tokenpulse-agent.plist"
  LOG_DIR="${HOME}/Library/Logs/tokenpulse"
  mkdir -p "$LAUNCH_AGENTS_DIR" "$LOG_DIR"

  XML_BIN_PATH="$(xml_escape "$BIN_PATH")"
  XML_CONFIG_FILE="$(xml_escape "$CONFIG_FILE")"
  XML_LOG_DIR="$(xml_escape "$LOG_DIR")"

  cat > "$PLIST_FILE" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.tjredwolf.tokenpulse-agent</string>
  <key>ProgramArguments</key>
  <array>
    <string>${XML_BIN_PATH}</string>
    <string>run</string>
    <string>--config</string>
    <string>${XML_CONFIG_FILE}</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>${XML_LOG_DIR}/agent.log</string>
  <key>StandardErrorPath</key>
  <string>${XML_LOG_DIR}/agent.err.log</string>
</dict>
</plist>
EOF

  launchctl unload "$PLIST_FILE" >/dev/null 2>&1 || true
  launchctl load -w "$PLIST_FILE"
  echo "Registered and started launchd agent: ${PLIST_FILE}"
fi

echo "TokenPulse Agent installation complete."
