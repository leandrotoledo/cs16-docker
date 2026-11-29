#!/usr/bin/env bash
set -euo pipefail

# Poll the running CS 1.6 server with a real A2S_INFO UDP query via bash's /dev/udp.

# Stopped on purpose from the web front end: the container is healthy, the
# game server is just switched off until someone presses Start Server.
[ -f /tmp/cs16web.stopped ] && exit 0

PORT="${PORT:-27015}"
[[ "$PORT" =~ ^[0-9]+$ ]] || PORT=27015

# Single datagram read: UDP returns one packet per read().
RESPONSE_HEX=$(timeout 3 bash -c "
  exec 3<>/dev/udp/127.0.0.1/${PORT} || exit 1
  printf '\xff\xff\xff\xffTSource Engine Query\x00' >&3
  dd bs=4096 count=1 <&3 2>/dev/null | head -c 4 | od -An -tx1 | tr -d ' \n'
")

[ "$RESPONSE_HEX" = "ffffffff" ]
