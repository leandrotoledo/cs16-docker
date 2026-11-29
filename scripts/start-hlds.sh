#!/usr/bin/env bash
# Launch HLDS with the current environment. Called by entrypoint.sh (plain
# mode) or by cs16-web each time the server is started from the browser, with
# SERVER_NAME / START_MAP / MAX_PLAYERS / SV_LAN / RCON_PASSWORD / EXTRA_ARGS
# taken from the Start Dedicated Server dialog.
set -euo pipefail

HLDS_DIR="/opt/steam/hlds"
CSTRIKE_DIR="${HLDS_DIR}/cstrike"

SERVER_NAME="${SERVER_NAME:-CS 1.6 LAN Server}"
MAX_PLAYERS="${MAX_PLAYERS:-10}"
START_MAP="${START_MAP:-de_dust2}"
PORT="${PORT:-27015}"
SV_LAN="${SV_LAN:-1}"
SV_PASSWORD="${SV_PASSWORD:-}"
RCON_PASSWORD="${RCON_PASSWORD:-changeme}"
FASTDL_URL="${FASTDL_URL:-}"
EXTRA_ARGS="${EXTRA_ARGS:-}"

# Write env-driven cvars into autoexec.cfg so spaces (e.g. SERVER_NAME) are
# preserved safely instead of being word-split by Valve's hlds_run wrapper, and
# so explicit overrides in ./config/server.cfg still take precedence (server.cfg
# executes after autoexec.cfg).
escape_cfg() {
  printf '%s' "$1" | tr -d '\r\n' | sed 's/"/\\"/g'
}

cat > "${CSTRIKE_DIR}/autoexec.cfg" <<EOF
// Auto-generated at every server start by cs16-docker start-hlds.sh
hostname "$(escape_cfg "$SERVER_NAME")"
sv_lan "$(escape_cfg "$SV_LAN")"
rcon_password "$(escape_cfg "$RCON_PASSWORD")"
sv_password "$(escape_cfg "$SV_PASSWORD")"
sv_downloadurl "$(escape_cfg "$FASTDL_URL")"
EOF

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
