# server-rcon-lifecycle Specification

## Purpose

Ensures the supervisor's GoldSrc RCON client cleanly resets session state across HLDS restarts, recovers from stale challenges, and reports bounded startup readiness diagnostics.

## Requirements

### Requirement: RCON session reset across server restarts
The supervisor SHALL invalidate any cached RCON UDP socket, challenge token, and password-lockout flag whenever the supervised HLDS process stops or starts, even when the address and RCON password are unchanged.

#### Scenario: Restarting with unchanged RCON password
- **WHEN** an administrator starts HLDS, stops it, and starts it again with the same port and RCON password
- **THEN** the supervisor discards the previous process's RCON challenge, fetches a fresh challenge from the new HLDS process, and transitions to `running` with `ready=true`

### Requirement: Stale RCON challenge recovery before lockout
The supervisor's RCON client SHALL refresh its challenge and retry once when a command receives a `"Bad rcon_password."` response on the first attempt before latching password lockout.

#### Scenario: Stale challenge rejected without Bad challenge suffix
- **WHEN** an HLDS instance rejects an RCON packet with `"Bad rcon_password.\n"` due to an expired or mismatched challenge
- **THEN** the client clears the cached challenge, requests a new challenge, and retries the command once before reporting `ErrBadPassword`

#### Scenario: Genuine wrong RCON password still latches
- **WHEN** the server rejects both the initial attempt and the fresh-challenge retry with `"Bad rcon_password."`
- **THEN** the client latches lockout and returns `ErrBadPassword` so background polling does not trigger `sv_rcon_maxfailures` IP bans

### Requirement: Startup RCON timeout diagnostic
The supervisor SHALL surface an explanatory status error when HLDS has not answered RCON within a bounded startup window instead of spinning silently on `"Starting server..."`.

#### Scenario: HLDS stays alive without answering RCON
- **WHEN** the supervised HLDS process remains in `starting` phase past the startup RCON grace window without completing initial setup
- **THEN** the supervisor records a non-empty diagnostic error in state while continuing to allow RCON readiness or `Stop Server` recovery
