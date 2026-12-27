#!/usr/bin/env bash
set -euo pipefail

REPO="TJRedwolf/tokenpulse"
BINARY_NAME="tokenpulse-agent"

HUB_URL=""
DEVICE_TOKEN=""
DEVICE_NAME=""
VERSION="latest"
SKIP_CHECKSUM="false"
UNINSTALL="false"

usage() {
  cat <<EOF
Usage: install.sh --url <hub_url> --token <device_token> [--name <device_name>] [--version <tag>] [--skip-checksum]
       install.sh --uninstall

Options:
  --url            TokenPulse Hub URL (required, e.g. https://tokens.example.com)
  --token          Device Bearer token from Hub UI (required)
  --name           Display name for this device (default: hostname)
  --version        Release tag to install (default: latest)
  --skip-checksum  Skip SHA-256 verification (not recommended)
  --uninstall      Stop and remove TokenPulse Agent, service files, and local state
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

is_loopback_host() {
  local host="$1"
  case "$host" in
    localhost|::1|'[::1]') return 0 ;;
    *.localhost) return 0 ;;
  esac
  if [[ "$host" =~ ^127\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]]; then
    local octet
    for octet in "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}"; do
      if (( 10#$octet > 255 )); then
        return 1
      fi
    done
    return 0
  fi
  return 1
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
    --uninstall)
      UNINSTALL="true"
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

resolve_user_home() {
  local user="$1"
  local resolved=""
  if command -v getent >/dev/null 2>&1; then
    resolved="$(getent passwd "$user" 2>/dev/null | cut -d: -f6 || true)"
  elif command -v dscl >/dev/null 2>&1; then
    resolved="$(dscl . -read "/Users/${user}" NFSHomeDirectory 2>/dev/null | awk '{print $2}' || true)"
  fi
  if [[ -n "$resolved" ]] && [[ -d "$resolved" ]]; then
    printf '%s' "$resolved"
  fi
}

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

uninstall_agent() {
  local os target_home target_user target_uid
  os="$(detect_os)"
  target_home="$HOME"
  target_user=""
  target_uid="$(id -u)"
  if [[ "$(id -u)" -eq 0 ]] && [[ -n "${SUDO_USER:-}" ]] && [[ "${SUDO_USER}" != "root" ]]; then
    local sudo_home
    target_user="$SUDO_USER"
    target_uid="$(id -u "$SUDO_USER" 2>/dev/null || id -u)"
    sudo_home="$(resolve_user_home "$SUDO_USER")"
    if [[ -n "$sudo_home" ]]; then
      target_home="$sudo_home"
    fi
  fi

  local user_unit_file="${target_home}/.config/systemd/user/tokenpulse-agent.service"
  local had_user_unit="false"
  if [[ -f "$user_unit_file" ]]; then
    had_user_unit="true"
  fi

  if [[ "$os" == "linux" ]] && command -v systemctl >/dev/null 2>&1; then
    if [[ "$(id -u)" -eq 0 ]]; then
      if [[ -n "$target_user" ]] && [[ "$had_user_unit" == "true" ]]; then
        local runtime_dir="/run/user/${target_uid}"
        local stopped_user_unit="false"
        if [[ -d "$runtime_dir" ]]; then
          if command -v runuser >/dev/null 2>&1; then
            if runuser -u "$target_user" -- env XDG_RUNTIME_DIR="$runtime_dir" DBUS_SESSION_BUS_ADDRESS="unix:path=${runtime_dir}/bus" systemctl --user disable --now tokenpulse-agent.service >/dev/null 2>&1; then
              stopped_user_unit="true"
            fi
          elif command -v su >/dev/null 2>&1; then
            if su -s /bin/sh "$target_user" -c "XDG_RUNTIME_DIR='${runtime_dir}' DBUS_SESSION_BUS_ADDRESS='unix:path=${runtime_dir}/bus' systemctl --user disable --now tokenpulse-agent.service" >/dev/null 2>&1; then
              stopped_user_unit="true"
            fi
          fi
        fi
        if [[ "$stopped_user_unit" != "true" ]]; then
          echo "Note: could not stop user systemd service for ${target_user} via sudo; run 'systemctl --user disable --now tokenpulse-agent.service' as ${target_user} if it is still running." >&2
        fi
      fi
      systemctl disable --now tokenpulse-agent.service >/dev/null 2>&1 || true
    else
      systemctl --user disable --now tokenpulse-agent.service >/dev/null 2>&1 || true
      if [[ -f "/etc/systemd/system/tokenpulse-agent.service" ]]; then
        echo "Note: system service /etc/systemd/system/tokenpulse-agent.service detected; re-run with sudo to remove it." >&2
      fi
    fi
  elif [[ "$os" == "darwin" ]] && command -v launchctl >/dev/null 2>&1; then
    launchctl bootout "gui/${target_uid}/com.tjredwolf.tokenpulse-agent" >/dev/null 2>&1 || true
    launchctl bootout "gui/${target_uid}/com.tokenpulse.agent" >/dev/null 2>&1 || true
    launchctl unload "${target_home}/Library/LaunchAgents/com.tjredwolf.tokenpulse-agent.plist" >/dev/null 2>&1 || true
    launchctl unload "${target_home}/Library/LaunchAgents/com.tokenpulse.agent.plist" >/dev/null 2>&1 || true
  fi

  rm -f "$user_unit_file"
  if [[ "$os" == "linux" ]] && [[ "$had_user_unit" == "true" ]] && command -v systemctl >/dev/null 2>&1; then
    if [[ "$(id -u)" -ne 0 ]]; then
      systemctl --user daemon-reload >/dev/null 2>&1 || true
    elif [[ -n "$target_user" ]] && [[ -d "/run/user/${target_uid}" ]]; then
      if command -v runuser >/dev/null 2>&1; then
        runuser -u "$target_user" -- env XDG_RUNTIME_DIR="/run/user/${target_uid}" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/${target_uid}/bus" systemctl --user daemon-reload >/dev/null 2>&1 || true
      elif command -v su >/dev/null 2>&1; then
        su -s /bin/sh "$target_user" -c "XDG_RUNTIME_DIR='/run/user/${target_uid}' DBUS_SESSION_BUS_ADDRESS='unix:path=/run/user/${target_uid}/bus' systemctl --user daemon-reload" >/dev/null 2>&1 || true
      fi
    fi
  fi
  rm -f "${target_home}/Library/LaunchAgents/com.tjredwolf.tokenpulse-agent.plist"
  rm -f "${target_home}/Library/LaunchAgents/com.tokenpulse.agent.plist"
  rm -rf "${target_home}/Library/Logs/tokenpulse"
  rm -f "${target_home}/.local/bin/${BINARY_NAME}" "${target_home}/.local/bin/${BINARY_NAME}.old"
  if [[ "$(id -u)" -eq 0 ]] || [[ -w "/etc/systemd/system" ]]; then
    if [[ -f "/etc/systemd/system/tokenpulse-agent.service" ]]; then
      rm -f "/etc/systemd/system/tokenpulse-agent.service"
      command -v systemctl >/dev/null 2>&1 && systemctl daemon-reload >/dev/null 2>&1 || true
    fi
  fi
  if [[ "$(id -u)" -eq 0 ]] || [[ -w "/usr/local/bin" ]]; then
    rm -f "/usr/local/bin/${BINARY_NAME}" "/usr/local/bin/${BINARY_NAME}.old"
  fi
  rm -rf "${target_home}/.config/tokenpulse" "${target_home}/.local/state/tokenpulse"
  echo "TokenPulse Agent uninstalled."
}

if [[ "$UNINSTALL" == "true" ]]; then
  uninstall_agent
  exit 0
fi

for cmd in curl tar; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "Error: required command '$cmd' is not installed." >&2
    exit 1
  fi
done

if [[ -z "$HUB_URL" || -z "$DEVICE_TOKEN" ]]; then
  echo "Error: --url and --token are required." >&2
  usage >&2
  exit 1
fi

if [[ -z "$DEVICE_NAME" ]]; then
  DEVICE_NAME="$(hostname 2>/dev/null || echo 'tokenpulse-device')"
fi

HUB_URL="${HUB_URL%/}"
HUB_URL_LOWER="$(printf '%s' "$HUB_URL" | tr '[:upper:]' '[:lower:]')"
if [[ "$HUB_URL_LOWER" == http://* ]]; then
  hostport="${HUB_URL_LOWER#http://}"
  hostport="${hostport%%/*}"
  hostport="${hostport##*@}"
  if [[ "$hostport" == \[* ]]; then
    host="${hostport#[}"
    host="${host%%]*}"
  else
    host="${hostport%%:*}"
  fi
  if ! is_loopback_host "$host"; then
    echo "Warning: Hub URL uses plain HTTP; the device token and usage metadata will be sent unencrypted. Prefer HTTPS or a loopback address." >&2
  fi
fi
OS="$(detect_os)"
ARCH="$(detect_arch)"
ARCHIVE="${BINARY_NAME}_${OS}_${ARCH}.tar.gz"

if [[ "$VERSION" == "latest" ]]; then
  BASE_URL="https://github.com/${REPO}/releases/latest/download"
else
  if ! [[ "$VERSION" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]]; then
    echo "Error: invalid --version '${VERSION}' (expected 'latest' or semver tag like v0.5.2)." >&2
    exit 1
  fi
  if [[ "$VERSION" != v* ]]; then
    VERSION="v${VERSION}"
  fi
  BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
fi

TMP_DIR="$(mktemp -d)"
STAGE_PATH=""
CONFIG_TMP=""
trap 'rm -rf "$TMP_DIR"; rm -f "${STAGE_PATH:-}" "${CONFIG_TMP:-}"' EXIT

cache_bust_token() {
  printf '%s-%s' "$(date +%s)" "$$"
}

download_hub_file() {
  local base="$1"
  local file="$2"
  local dest="$3"
  local bust="$4"
  curl -fsSL \
    -H "Cache-Control: no-cache" \
    -H "Pragma: no-cache" \
    "${base}/${file}?_cb=${bust}" \
    -o "$dest"
}

compute_sha256() {
  local target="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$target" | awk '{print tolower($1)}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$target" | awk '{print tolower($1)}'
  else
    return 1
  fi
}

echo "Downloading ${BINARY_NAME} (${OS}/${ARCH}, version: ${VERSION})..."
DOWNLOAD_BASE=""
FROM_HUB="false"
CACHE_BUST="$(cache_bust_token)"
if [[ "$VERSION" == "latest" ]]; then
  HUB_DOWNLOAD_BASE="${HUB_URL}/downloads"
  PUB_CFG="$(curl -fsSL -H "Cache-Control: no-cache" -H "Pragma: no-cache" "${HUB_URL}/api/tokenpulse/public-config?_cb=${CACHE_BUST}" 2>/dev/null || true)"
  if [[ -n "$PUB_CFG" ]] && [[ "$PUB_CFG" == *'"versioned_downloads":true'* ]]; then
    RAW_HUB_VER="$(printf '%s' "$PUB_CFG" | sed -n 's/.*"hub_version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
    if [[ "$RAW_HUB_VER" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]]; then
      if [[ "$RAW_HUB_VER" != v* ]]; then
        RAW_HUB_VER="v${RAW_HUB_VER}"
      fi
      HUB_DOWNLOAD_BASE="${HUB_URL}/downloads/${RAW_HUB_VER}"
    fi
  fi
  if download_hub_file "$HUB_DOWNLOAD_BASE" "$ARCHIVE" "${TMP_DIR}/${ARCHIVE}" "$CACHE_BUST" 2>/dev/null; then
    DOWNLOAD_BASE="$HUB_DOWNLOAD_BASE"
    FROM_HUB="true"
  fi
fi

if [[ -z "$DOWNLOAD_BASE" ]]; then
  curl -fsSL "${BASE_URL}/${ARCHIVE}" -o "${TMP_DIR}/${ARCHIVE}"
  DOWNLOAD_BASE="${BASE_URL}"
fi

# Verify SHA-256 checksum (fail-closed unless --skip-checksum is passed)
if [[ "$SKIP_CHECKSUM" == "true" ]]; then
  echo "Warning: skipping SHA-256 checksum verification (--skip-checksum)." >&2
else
  verify_checksum() {
    local bust="$1"
    if [[ "$FROM_HUB" == "true" ]]; then
      if ! download_hub_file "$DOWNLOAD_BASE" "checksums.txt" "${TMP_DIR}/checksums.txt" "$bust"; then
        echo "Error: failed to download checksums.txt from ${DOWNLOAD_BASE}. Pass --skip-checksum only in trusted offline environments." >&2
        return 2
      fi
    else
      if ! curl -fsSL "${DOWNLOAD_BASE}/checksums.txt" -o "${TMP_DIR}/checksums.txt"; then
        echo "Error: failed to download checksums.txt from ${DOWNLOAD_BASE}. Pass --skip-checksum only in trusted offline environments." >&2
        return 2
      fi
    fi
    EXPECTED_HASH="$(awk -v f="${ARCHIVE}" '$2 == f || $2 == "*" f { print tolower($1); exit }' "${TMP_DIR}/checksums.txt")"
    if [[ -z "$EXPECTED_HASH" ]] || ! [[ "$EXPECTED_HASH" =~ ^[0-9a-f]{64}$ ]]; then
      echo "Error: valid SHA-256 checksum entry for ${ARCHIVE} not found in checksums.txt." >&2
      return 2
    fi
    if ! ACTUAL_HASH="$(compute_sha256 "${TMP_DIR}/${ARCHIVE}")"; then
      echo "Error: neither sha256sum nor shasum is installed to verify ${ARCHIVE}. Pass --skip-checksum to bypass." >&2
      return 2
    fi
    [[ "$ACTUAL_HASH" == "$EXPECTED_HASH" ]]
  }

  verify_rc=0
  verify_checksum "$CACHE_BUST" || verify_rc=$?
  if [[ "$verify_rc" -eq 1 ]] && [[ "$FROM_HUB" == "true" ]]; then
    echo "Warning: checksum mismatch on first download of ${ARCHIVE}; retrying with cache bypass..." >&2
    RETRY_BUST="$(cache_bust_token)-retry"
    download_hub_file "$DOWNLOAD_BASE" "$ARCHIVE" "${TMP_DIR}/${ARCHIVE}" "$RETRY_BUST"
    verify_rc=0
    verify_checksum "$RETRY_BUST" || verify_rc=$?
  fi
  if [[ "$verify_rc" -eq 2 ]]; then
    exit 1
  elif [[ "$verify_rc" -ne 0 ]]; then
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
STAGE_PATH=""
echo "Installed binary to ${BIN_PATH}"

TARGET_USER=""
TARGET_GROUP=""
TARGET_HOME="$HOME"
if [[ "$(id -u)" -eq 0 ]] && [[ -n "${SUDO_USER:-}" ]] && [[ "${SUDO_USER}" != "root" ]]; then
  TARGET_USER="$SUDO_USER"
  TARGET_GROUP="$(id -gn "$TARGET_USER" 2>/dev/null || echo "$TARGET_USER")"
  SUDO_HOME="$(resolve_user_home "$TARGET_USER")"
  if [[ -n "$SUDO_HOME" ]]; then
    TARGET_HOME="$SUDO_HOME"
  fi
fi

# Write config atomically with 0600 permissions and without following symlinks
CONFIG_DIR="${TARGET_HOME}/.config/tokenpulse"
CONFIG_FILE="${CONFIG_DIR}/config.yaml"
if [[ -L "$CONFIG_DIR" ]]; then
  echo "Error: refusing to write configuration into symlink directory ${CONFIG_DIR}." >&2
  exit 1
fi
mkdir -p "$CONFIG_DIR"
chmod 700 "$CONFIG_DIR"

if [[ -L "$CONFIG_FILE" ]]; then
  echo "Error: refusing to overwrite symlink configuration file ${CONFIG_FILE}." >&2
  exit 1
fi
if [[ -f "$CONFIG_FILE" ]]; then
  BACKUP_FILE="${CONFIG_FILE}.bak"
  if [[ ! -L "$BACKUP_FILE" ]]; then
    (
      umask 077
      cp "$CONFIG_FILE" "$BACKUP_FILE"
    )
    chmod 600 "$BACKUP_FILE"
    echo "Backed up existing configuration to ${BACKUP_FILE}"
  fi
fi

YAML_URL="$(yaml_escape "$HUB_URL")"
YAML_TOKEN="$(yaml_escape "$DEVICE_TOKEN")"
YAML_NAME="$(yaml_escape "$DEVICE_NAME")"

CONFIG_TMP="$(umask 077 && mktemp "${CONFIG_DIR}/.config.yaml.tmp.XXXXXX")"
cat > "$CONFIG_TMP" <<EOF
url: "${YAML_URL}"
token: "${YAML_TOKEN}"
name: "${YAML_NAME}"
EOF
chmod 600 "$CONFIG_TMP"
if [[ -n "$TARGET_USER" ]]; then
  chown "${TARGET_USER}:${TARGET_GROUP}" "$CONFIG_TMP"
fi
mv -f "$CONFIG_TMP" "$CONFIG_FILE"
CONFIG_TMP=""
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
    READ_WRITE_PATHS="\"${CONFIG_DIR}\" \"${STATE_DIR}\""
    if [[ -n "$TARGET_USER" ]]; then
      USER_LINE="User=${TARGET_USER}"
      GROUP_LINE="Group=${TARGET_GROUP}"
    else
      READ_WRITE_PATHS="\"${CONFIG_DIR}\" \"${STATE_DIR}\" \"${INSTALL_DIR}\""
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
ReadWritePaths=${READ_WRITE_PATHS}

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
    if command -v loginctl >/dev/null 2>&1; then
      LINGER_STATE="$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null || true)"
      if [[ "$LINGER_STATE" != "yes" ]]; then
        echo "Tip: on headless Linux servers, run 'sudo loginctl enable-linger $(id -un)' so the user service keeps running after logout."
      fi
    fi
  else
    echo "Warning: systemd not available; run manually with: \"${BIN_PATH}\" run --config \"${CONFIG_FILE}\""
  fi
elif [[ "$OS" == "darwin" ]]; then
  LAUNCH_AGENTS_DIR="${TARGET_HOME}/Library/LaunchAgents"
  PLIST_FILE="${LAUNCH_AGENTS_DIR}/com.tjredwolf.tokenpulse-agent.plist"
  LOG_DIR="${TARGET_HOME}/Library/Logs/tokenpulse"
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

  MAC_UID="$(id -u)"
  if [[ -n "$TARGET_USER" ]]; then
    chown "${TARGET_USER}:${TARGET_GROUP}" "$PLIST_FILE"
    chown -R "${TARGET_USER}:${TARGET_GROUP}" "$LOG_DIR"
    MAC_UID="$(id -u "$TARGET_USER" 2>/dev/null || id -u)"
  fi
  launchctl bootout "gui/${MAC_UID}/com.tjredwolf.tokenpulse-agent" >/dev/null 2>&1 || launchctl unload "$PLIST_FILE" >/dev/null 2>&1 || true
  if ! launchctl bootstrap "gui/${MAC_UID}" "$PLIST_FILE" >/dev/null 2>&1; then
    if [[ -n "$TARGET_USER" ]]; then
      echo "Warning: could not bootstrap LaunchAgent into gui/${MAC_UID} under sudo; run 'launchctl bootstrap gui/${MAC_UID} \"${PLIST_FILE}\"' as ${TARGET_USER} (or re-run install.sh without sudo)." >&2
    else
      launchctl load -w "$PLIST_FILE"
    fi
  fi
  echo "Registered and started launchd agent: ${PLIST_FILE}"
fi

echo "TokenPulse Agent installation complete."
