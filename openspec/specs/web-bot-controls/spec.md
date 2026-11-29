# web-bot-controls Specification

## Purpose

Enables administrators to configure Counter-Strike 1.6 CPU players (enable toggle, fill/count mode, quota, difficulty, and join-after-player behavior) from both the Start Dedicated Server dialog and a live Bots tab in the running 2003 HLDS Web UI.

## Requirements

### Requirement: Persistent bot settings with environment defaults
The supervisor SHALL persist bot settings (`botsEnabled`, `botQuotaMode`, `botQuota`, `botDifficulty`, `botWaitForPlayer`) in `/data/state.json`, seed first-boot defaults from environment variables, and upgrade older state files cleanly.

#### Scenario: First-boot defaults without environment overrides
- **WHEN** the container starts with no existing `/data/state.json` and no bot environment variables set
- **THEN** bot settings default to `botsEnabled=false`, `botQuotaMode="fill"`, `botQuota=8`, `botDifficulty=2` (Normal), and `botWaitForPlayer=true`

#### Scenario: Upgrading pre-existing state file without bot fields
- **WHEN** the container loads a pre-existing `/data/state.json` created before bot settings existed
- **THEN** `botsEnabled` remains `false` while `botQuotaMode`, `botQuota`, `botDifficulty`, and `botWaitForPlayer` are populated with valid non-zero UI defaults

#### Scenario: Invalid bot parameters rejected
- **WHEN** a client submits a `botQuotaMode` outside `fill`/`normal`, `botQuota` outside `1..32`, or `botDifficulty` outside `0..4`
- **THEN** the API rejects the request with HTTP `400` and an explanatory error message

### Requirement: Start Dedicated Server dialog bot options
The Start Dedicated Server dialog SHALL display an **Enable Bots (CPU players)** checkbox that reveals Bot Mode, Target players / Bot count, Difficulty (`Beginner`, `Easy`, `Normal`, `Hard`, `Expert`), and Wait-for-player controls only when checked.

#### Scenario: Bots unchecked keeps dialog compact
- **WHEN** **Enable Bots (CPU players)** is unchecked in the Start Dedicated Server dialog
- **THEN** the secondary bot configuration fields are hidden and starting the server launches with zero bots

#### Scenario: Starting server with bots enabled
- **WHEN** the administrator checks **Enable Bots (CPU players)**, selects mode, count, difficulty, and clicks **Start Server**
- **THEN** the server launches with those bot settings applied, auto-vacating slots so human players are never blocked from joining

### Requirement: Live Bots tab in the running Web UI
The running server window SHALL include a **Bots** tab allowing the administrator to enable, disable, or tune bot mode, quota, difficulty, and wait-for-player behavior on a running server without restarting HLDS.

#### Scenario: Enabling or tuning bots on a running server
- **WHEN** the administrator updates bot settings on the **Bots** tab and clicks **Apply** via `POST /api/bots`
- **THEN** the supervisor persists the settings, rewrites `bots.cfg` for future map changes, and applies the updated bot quota, mode, and difficulty immediately over RCON

#### Scenario: Disabling bots on a running server removes active bots
- **WHEN** the administrator unchecks **Enable Bots (CPU players)** on the **Bots** tab and clicks **Apply**
- **THEN** the supervisor sets the bot quota to `0`, removes all active bots immediately via RCON, and persists `botsEnabled=false`

### Requirement: Bot-aware player counts and ban protection
The Web UI SHALL distinguish bots from human players in player summaries and prevent banning `BOT` entries from the **Players** tab while still allowing individual bots to be kicked.

#### Scenario: Selecting a bot row on the Players tab
- **WHEN** the administrator selects a player row whose Auth ID is `BOT` on the **Players** tab
- **THEN** the **Ban** button is disabled while the **Kick** button remains enabled

#### Scenario: Active bots reflected in Main and Players summaries
- **WHEN** one or more bots are active on the server
- **THEN** the **Main** and **Players** tabs display the active bot count alongside total active players
