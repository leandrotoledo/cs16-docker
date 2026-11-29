# Design

## Context

See `proposal.md` for motivation. In `server/rcon.go`, `RCON.Configure(addr, password)` returns early when `addr == r.addr && password == r.password`. When HLDS is stopped via `Controller.Stop()` and restarted via `Controller.Start()` with the same `PORT` and `RCON_PASSWORD` (the common `.env` configuration), the dead process's `r.challenge` and any `r.locked` state survive into the new run. Real ReHLDS `SV_Rcon` replies `"Bad rcon_password.\n"` (without `"Bad challenge."`) for a mismatched challenge, causing `RCON.Exec` to latch `r.locked = true` on attempt 0 and block `Controller.setup()` indefinitely.

`server/dev/e2e.js` previously masked this by changing `f-rcon` between the first and second start, and `server/dev/fakehlds/main.go` masked it by returning `"Bad rcon_password.\nBad challenge.\n"` on stale challenges.

## Goals / Non-Goals

**Goals:**
- Guarantee a clean RCON challenge/socket state on every `Stop` and `Start`.
- Handle ReHLDS's `"Bad rcon_password.\n"` stale-challenge response gracefully without losing `sv_rcon_maxfailures` protection against genuine bad passwords.
- Expose a clear diagnostic in `StateView.Error` if `setup()` fails to reach RCON within ~30 seconds.
- Align `fakehlds` and E2E/unit tests with real ReHLDS behavior.

**Non-Goals:**
- Changing the GoldSrc UDP RCON protocol or removing `r.locked` lockout protection for genuinely wrong passwords.
- Streaming HLDS `stdout`/`stderr` into the Web Console during `starting` (separate enhancement).

## Decisions

### 1. Explicit RCON Reset on Both `Stop` and `Start`
- **Choice**: Call `c.rcon.Close()` in `Controller.stop()` (and/or `resetLocked()`), and either add `RCON.Reset()` called in `Controller.Start()` or remove the early-return cache bypass in `RCON.Configure()`. Keeping `RCON.Close()` on stop/reset plus `RCON.Reset()` (or unconditional `closeLocked()` in `Configure`) ensures no socket, challenge, or lockout state ever crosses process boundaries.
- **Alternative**: Only clearing `r.challenge` in `Stop()`. Rejected because `Start()` can also follow a crash (`wait()`) or an `ErrBadPassword` lockout.

### 2. Retry Once on `"Bad rcon_password."` Before Latching
- **Choice**: In `RCON.Exec`, treat `strings.HasPrefix(out, "Bad rcon_password.")` on `attempt == 0` the same as `"Bad rcon_password.\nBad challenge."`: clear `r.challenge = ""` and `continue` to fetch a fresh challenge and retry once. Only set `r.locked = true` when `attempt > 0`.
- **Rationale**: Costs at most 2 failed attempts (well below ReHLDS's default `sv_rcon_maxfailures 10`) while recovering cleanly if HLDS rotates or drops a challenge mid-session.

### 3. Bounded Startup Diagnostic in `Controller.setup()`
- **Choice**: In `Controller.setup()`, if `c.phase == "starting"` and `time.Since(c.startedAt) > 30*time.Second` without RCON answering (and `c.lastErr == ""`), set `c.lastErr` to a clear diagnostic (e.g. `"HLDS has not answered RCON after 30s. Check docker logs for startup errors."`) and broadcast `c.changedLocked()`, while continuing to poll until HLDS answers or is stopped.
- **Rationale**: Prevents silent infinite spinners while remaining non-fatal if a slow host finishes booting a few seconds later.

### 4. Align `fakehlds` and E2E Regression Coverage
- **Choice**: Update `server/dev/fakehlds/main.go` to return `"Bad rcon_password.\n"` (not `"Bad challenge."`) when a client presents a stale challenge, matching ReHLDS; add a unit test in `server/proto_test.go` for `Stop`/`Start` with identical `addr` + `password`; and keep the same RCON password across `Stop` -> `Start` in `server/dev/e2e.js`.

## Risks / Trade-offs

- **[2 RCON failures instead of 1 on genuinely wrong password]** → Still far below ReHLDS's `sv_rcon_maxfailures` (default `10`), and `r.locked = true` still latches after the retry so background `tick()` never loops.
- **[30s diagnostic fires during an unusually slow first boot]** → Non-fatal: `setup()` keeps polling and clears `c.lastErr = ""` as soon as RCON answers.
