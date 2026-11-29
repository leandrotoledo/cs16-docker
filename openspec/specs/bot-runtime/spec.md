# bot-runtime Specification

## Purpose

Provides zero-maintenance Counter-Strike 1.6 CPU player support on stock and custom maps with persistent navigation data, safe disabled-by-default server behavior, and clean per-map mode teardown.

## Requirements

### Requirement: Bot plugin verified and loaded in Metamod-R
The container image SHALL verify the bot plugin archive by SHA-256 at build time and load it through Metamod-R alongside AMX Mod X without replacing Valve's stock Counter-Strike GameDLL.

#### Scenario: Build-time checksum verification
- **WHEN** the container image is built from the asset manifest
- **THEN** the build verifies the bot archive's SHA-256 checksum and installs the plugin binary and configuration into `cstrike/addons/`

#### Scenario: Existing AMX Mod X map-mode hooks apply to bots
- **WHEN** bots spawn or die on maps with weapon restrictions or instant respawn
- **THEN** standard player entity hooks strip disallowed weapons, equip map-mode loadouts, and trigger instant respawn identically to human players

### Requirement: Bots disabled and telemetry off by default
The server SHALL start with zero bots unless explicitly enabled by configuration or the Web UI, and SHALL NOT automatically upload navigation data to external endpoints.

#### Scenario: Default server boot without bots enabled
- **WHEN** the server starts with default settings (`BotsEnabled` false) and transitions across maps
- **THEN** zero bots join the server on both the initial map and subsequent `changelevel` transitions

#### Scenario: Outbound graph collection disabled
- **WHEN** the bot plugin initializes on any map
- **THEN** automatic outbound upload of generated navigation graphs is disabled by default

### Requirement: Zero-maintenance custom map navigation with persistent cache
The server SHALL resolve map navigation automatically from cached graphs, online graph downloads, or automatic in-engine map analysis, and SHALL persist navigation files in `/data` across container restarts.

#### Scenario: Custom map graph persisted across container restart
- **WHEN** the bot plugin downloads or auto-analyzes a navigation graph for a custom map
- **THEN** the resulting graph file is stored in the persistent `/data` volume and reused without re-downloading or re-analyzing after a container restart

#### Scenario: Existing cached graphs preserved on startup
- **WHEN** the container starts with pre-existing custom map graphs in `/data`
- **THEN** container bootstrap preserves all existing graph files while seeding any missing bundled stock graphs

#### Scenario: Bot navigation files isolated from FastDL
- **WHEN** a client requests files under `addons/` or `.graph` extensions from the FastDL HTTP server
- **THEN** the FastDL listener responds with HTTP `404`

### Requirement: Specialty map bot behavior with clean teardown
The server SHALL adapt bot combat behavior for knife-only, HE-grenade, and instant-respawn aim maps, reset those overrides on every map change, and SHALL NOT automatically alter bot state on `surf_*` maps.

#### Scenario: Specialty map mode applied and torn down on next map
- **WHEN** the server loads `35hp_2`, `he_glass`, or an `aim_*` map and later changes to `de_dust2`
- **THEN** bots use knife-only, grenadier, or deathmatch respawn behavior on the specialty map and revert to standard round behavior on `de_dust2` while preserving the configured bot quota

#### Scenario: Surf maps do not override user bot choice
- **WHEN** the server changes to a `surf_*` map while bots are enabled
- **THEN** the server does not automatically disable, kick, or freeze bots on the host's behalf
