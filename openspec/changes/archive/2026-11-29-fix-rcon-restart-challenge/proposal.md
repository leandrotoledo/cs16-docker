# Proposal

## Why

Restarting the game server from the Web UI (`Stop Server` -> `Start Server`) with the same port and RCON password hangs indefinitely on `"Starting server..."` (leaving the **Configure** tab blank and **Change Map** disabled) because `RCON.Configure` skips clearing the dead HLDS process's cached challenge and `RCON.Exec` permanently latches `ErrBadPassword` on the first `"Bad rcon_password."` response.

## What Changes

- Invalidate cached RCON connection, challenge, and password-lockout state whenever the supervised HLDS process stops or starts—even when the target `addr` and `password` are unchanged.
- Retry once with a fresh RCON challenge on `"Bad rcon_password."` before latching `ErrBadPassword`, matching real ReHLDS `SV_Rcon` behavior when a challenge is stale.
- Surface a diagnostic status/error message if RCON setup has not completed after a bounded startup window instead of spinning silently on `"Starting server..."`.
- Update `fakehlds` to match ReHLDS's `"Bad rcon_password.\n"` response on stale challenges and add unit + E2E regression tests covering `Stop` -> `Start` with an unchanged RCON password.

## Capabilities

### New Capabilities
- `server-rcon-lifecycle`: Supervisor RCON client lifecycle across HLDS process restarts, stale-challenge recovery, and startup readiness timeout diagnostics.

### Modified Capabilities
<!-- None: existing specs only cover bot-runtime and web-bot-controls. -->

## Impact

- **Go Supervisor (`server/`)**: `rcon.go`, `server.go`, `proto_test.go`.
- **Test Double & E2E (`server/dev/`)**: `fakehlds/main.go`, `e2e.js`.
