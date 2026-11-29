# Tasks

## 1. RCON Client Reset & Stale Challenge Recovery

- [x] 1.1 Update `RCON.Configure` (or add `RCON.Reset`) in `server/rcon.go` so cached socket, challenge, and `locked` state are always cleared on server start/stop even when `addr` and `password` are unchanged; verify with `go test ./...` in `server/`.
- [x] 1.2 Update `RCON.Exec` in `server/rcon.go` to clear `r.challenge` and retry once on `attempt == 0` when receiving `"Bad rcon_password."` before latching `r.locked = true`, and add unit tests in `server/proto_test.go` covering stale-challenge recovery (with ReHLDS-style `"Bad rcon_password.\n"` reply), genuine bad-password lockout, and restart with identical `addr` + `password`; verify with `go test -v ./...`.

## 2. Supervisor Lifecycle & Startup Timeout Diagnostic

- [x] 2.1 Call `c.rcon.Close()` in `Controller.stop()` / `Controller.resetLocked()` in `server/server.go`, ensure `Controller.Start()` resets RCON state before launching `hlds_run`, and surface a diagnostic error in `Controller.setup()` if HLDS has not answered RCON after 30s; verify with `go test ./...` in `server/`.

## 3. Test Double & End-to-End Regression Coverage

- [x] 3.1 Update `server/dev/fakehlds/main.go` to reply `"Bad rcon_password.\n"` (matching real ReHLDS) on a stale challenge instead of `"Bad rcon_password.\nBad challenge.\n"`, and update `server/dev/e2e.js` to keep the same RCON password across `Stop Server` -> `Start Server`; verify the E2E suite passes against `server/dev/test.Dockerfile`.
