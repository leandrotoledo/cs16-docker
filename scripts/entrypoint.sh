#!/usr/bin/env bash
set -euo pipefail

HLDS_DIR="/opt/steam/hlds"
CSTRIKE_DIR="${HLDS_DIR}/cstrike"
CONFIG_MOUNT="/config"
FASTDL_STAGE="/opt/steam/fastdl"
FASTDL_MOUNT="/fastdl"

SERVER_NAME="${SERVER_NAME:-CS 1.6 LAN Server}"
MAX_PLAYERS="${MAX_PLAYERS:-10}"
START_MAP="${START_MAP:-de_dust2}"
PORT="${PORT:-27015}"
SV_LAN="${SV_LAN:-1}"
SV_PASSWORD="${SV_PASSWORD:-}"
RCON_PASSWORD="${RCON_PASSWORD:-changeme}"
RCON_PASSWORD_FILE="${RCON_PASSWORD_FILE:-}"
FASTDL_URL="${FASTDL_URL:-}"
AMXX_ADMIN_STEAMID="${AMXX_ADMIN_STEAMID:-}"
AMXX_ADMIN_IP="${AMXX_ADMIN_IP:-}"
AMXX_ADMIN_FLAGS="${AMXX_ADMIN_FLAGS:-abcdefghijklmnopqrstuv}"
EXTRA_ARGS="${EXTRA_ARGS:-}"

# Allow rcon_password from a mounted secret file instead of a plaintext env var.
if [ -n "$RCON_PASSWORD_FILE" ]; then
  if [ -f "$RCON_PASSWORD_FILE" ]; then
    RCON_PASSWORD="$(tr -d '\r\n' < "$RCON_PASSWORD_FILE")"
  else
    printf '\033[33mWarning: RCON_PASSWORD_FILE is set to %s but that file does not exist.\033[0m\n' "$RCON_PASSWORD_FILE"
  fi
fi

if [ "$RCON_PASSWORD" = "changeme" ]; then
  printf '\033[33mWarning: RCON_PASSWORD is still set to the default "changeme". Change it before exposing the server beyond a trusted LAN.\033[0m\n'
fi

# Overlay user-mounted /config into cstrike/ without rebuilding the image.
if [ -d "$CONFIG_MOUNT" ] && [ -n "$(ls -A "$CONFIG_MOUNT" 2>/dev/null)" ]; then
  echo "Syncing config overrides from ${CONFIG_MOUNT} into ${CSTRIKE_DIR}..."
  rsync --recursive --copy-links --exclude='README.md' "${CONFIG_MOUNT}/" "${CSTRIKE_DIR}/"
fi

# Populate the shared FastDL volume (served read-only by the nginx sidecar) with ONLY
# public client-downloadable assets (+ .bz2). Never copies configs, plugins, or binaries.
if [ -d "$FASTDL_MOUNT" ] && [ -w "$FASTDL_MOUNT" ] && [ -d "$FASTDL_STAGE" ]; then
  echo "Syncing FastDL assets into ${FASTDL_MOUNT}..."
  rsync --recursive --delete --copy-links "${FASTDL_STAGE}/" "${FASTDL_MOUNT}/"
  if [ -d "$CONFIG_MOUNT" ] && [ -n "$(ls -A "$CONFIG_MOUNT" 2>/dev/null)" ]; then
    rsync --recursive --copy-links \
      --include='*/' \
      --include='*.bsp' --include='*.bsp.bz2' \
      --include='*.res' --include='*.wad' --include='*.wad.bz2' \
      --include='*.wav' --include='*.wav.bz2' \
      --include='*.tga' --include='*.tga.bz2' \
      --include='*.spr' --include='*.spr.bz2' \
      --include='*.mdl' --include='*.mdl.bz2' \
      --include='*.bmp' --include='*.bmp.bz2' \
      --exclude='addons/***' --exclude='*' \
      --prune-empty-dirs \
      "${CONFIG_MOUNT}/" "${FASTDL_MOUNT}/"
  fi
fi

# Normalize FASTDL_URL to end with a trailing slash when set (required by GoldSrc).
if [ -n "$FASTDL_URL" ] && [[ "$FASTDL_URL" != */ ]]; then
  FASTDL_URL="${FASTDL_URL}/"
fi

# Write env-driven cvars into autoexec.cfg so spaces (e.g. SERVER_NAME) are
# preserved safely instead of being word-split by Valve's hlds_run wrapper, and
# so explicit overrides in ./config/server.cfg still take precedence (server.cfg
# executes after autoexec.cfg).
escape_cfg() {
  printf '%s' "$1" | tr -d '\r\n' | sed 's/"/\\"/g'
}

cat > "${CSTRIKE_DIR}/autoexec.cfg" <<EOF
// Auto-generated at container start by cs16-docker entrypoint.sh
hostname "$(escape_cfg "$SERVER_NAME")"
sv_lan "$(escape_cfg "$SV_LAN")"
rcon_password "$(escape_cfg "$RCON_PASSWORD")"
sv_password "$(escape_cfg "$SV_PASSWORD")"
sv_downloadurl "$(escape_cfg "$FASTDL_URL")"
EOF

# Inject AMX Mod X admins declared via environment variables into users.ini
# idempotently using a managed marker block so container restarts never duplicate entries.
USERS_INI="${CSTRIKE_DIR}/addons/amxmodx/configs/users.ini"
if [ -f "$USERS_INI" ]; then
  TMP_USERS="$(mktemp)"
  awk '
    /^; --- BEGIN cs16-docker env admins ---$/ { skip = 1; next }
    /^; --- END cs16-docker env admins ---$/   { skip = 0; next }
    !skip { print }
  ' "$USERS_INI" > "$TMP_USERS"

  if [ -n "$AMXX_ADMIN_STEAMID" ] || [ -n "$AMXX_ADMIN_IP" ]; then
    {
      echo ""
      echo "; --- BEGIN cs16-docker env admins ---"
      if [ -n "$AMXX_ADMIN_STEAMID" ]; then
        IFS=',' read -ra STEAM_IDS <<< "$AMXX_ADMIN_STEAMID"
        for raw_id in "${STEAM_IDS[@]}"; do
          steam_id="$(echo "$raw_id" | xargs)"
          if [ -n "$steam_id" ]; then
            printf '"%s" "" "%s" "ce"\n' "$steam_id" "$AMXX_ADMIN_FLAGS"
            echo "Configured AMX Mod X SteamID admin: ${steam_id} (flags: ${AMXX_ADMIN_FLAGS})" >&2
          fi
        done
      fi
      if [ -n "$AMXX_ADMIN_IP" ]; then
        IFS=',' read -ra ADMIN_IPS <<< "$AMXX_ADMIN_IP"
        for raw_ip in "${ADMIN_IPS[@]}"; do
          admin_ip="$(echo "$raw_ip" | xargs)"
          if [ -n "$admin_ip" ]; then
            printf '"%s" "" "%s" "de"\n' "$admin_ip" "$AMXX_ADMIN_FLAGS"
            echo "Configured AMX Mod X IP admin: ${admin_ip} (flags: ${AMXX_ADMIN_FLAGS})" >&2
          fi
        done
      fi
      echo "; --- END cs16-docker env admins ---"
    } >> "$TMP_USERS"
  fi

  mv "$TMP_USERS" "$USERS_INI"
fi

ARGS=(
  -game cstrike
  -console
  -norestart
  -port "$PORT"
  +ip 0.0.0.0
  +maxplayers "$MAX_PLAYERS"
  +map "$START_MAP"
  +sv_tags "cs16-docker,rehlds,amxmodx,quakesounds"
)

if [ -n "$EXTRA_ARGS" ]; then
  # shellcheck disable=SC2206
  EXTRA_ARR=($EXTRA_ARGS)
  ARGS+=("${EXTRA_ARR[@]}")
fi

if [ "$#" -gt 0 ]; then
  ARGS+=("$@")
fi

cat <<EOF
====================================================================
  cs16-docker — Counter-Strike 1.6 Dedicated Server (ReHLDS)
====================================================================
  Hostname:    ${SERVER_NAME}
  Map:         ${START_MAP}
  Max players: ${MAX_PLAYERS}
  Port:        ${PORT} (UDP/TCP)
  LAN mode:    ${SV_LAN}
====================================================================
EOF

cd "$HLDS_DIR"
exec ./hlds_run "${ARGS[@]}"
