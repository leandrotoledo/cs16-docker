# Proposal

## Why

Small LAN sessions (1–5 players) often lack enough humans for balanced Counter-Strike 1.6 rounds, and rotating across custom maps fails on legacy bot mods unless someone manually authors and maintains waypoint files. Adding an unmodified, zero-maintenance bot plugin with automatic custom-map navigation and first-class controls in the 2003 HLDS Web UI lets hosts enable, scale, and tune CPU players on demand without manual waypointing or RCON memorization.

## What Changes

- Bundle official unmodified **YaPB `4.4.957`** (`yapb-4.4.957-linux.tar.xz`, `The Unlicense`) in `manifest.json` (SHA-256 verified at image build time) and wire `addons/yapb/bin/yapb.so` into Metamod-R alongside AMX Mod X, with bots disabled (`yb_quota "0"`) and outbound graph telemetry disabled (`yb_graph_auto_collect_db "0"`) by default.
- Persist YaPB's navigation data directory (`cstrike/addons/yapb/data` -> `/data/yapb/data`) across container restarts so stock graphs (47 bundled), graphs auto-downloaded from `yapb.jeefo.net` (covering 9,700+ community maps, including 11 of the 12 bundled custom maps), and graphs auto-generated via `yb_graph_analyze_auto_start "1"` (e.g. `aim_texture` or user-added custom maps) are cached permanently.
- Manage bot configuration cleanly through `cstrike/bots.cfg` (executed by `server.cfg` after `ServerActivate`) and add per-map bot behavior hints to `35hp_2.cfg` (knife-only), `he_glass.cfg` (grenadier mode), and `prefix_aim.cfg` (CSDM instant-respawn mode) with clean teardown in `server.cfg`. Leave `prefix_surf.cfg` completely untouched so hosts remain in explicit control on `surf_*` maps.
- Extend `cs16-server` `Settings` (`/data/state.json` + optional `.env` first-boot defaults) and add `POST /api/bots` to persist bot settings, rewrite `cstrike/bots.cfg`, and apply changes live over RCON (including `yb removebots` when disabling bots on a running server).
- Add **Enable Bots (CPU players)** controls (Bot Mode `fill`/`normal`, Target players / Bot count `1`–`32`, Difficulty `0`–`4` Beginner–Expert, and Wait for human player) to the **Start Dedicated Server** dialog and to a dedicated **Bots** tab in the running HLDS Web UI window, plus human/bot count breakdowns on **Main**/**Players** and a disabled **Ban** button when a `BOT` row is selected.

## Capabilities

### New Capabilities
- `bot-runtime`: YaPB Metamod-R installation, persistent custom-map navigation graph caching under `/data/yapb/data`, `cstrike/bots.cfg` lifecycle across `server.cfg` map changes, and specialty per-map bot mode hints with teardown.
- `web-bot-controls`: Persistent bot settings (`Settings` + `.env` defaults), live `POST /api/bots` RCON synchronization, **Start Dedicated Server** bot options, the running window's **Bots** tab, and bot-aware **Main**/**Players** UI behavior.

### Modified Capabilities
<!-- None: no existing specs under openspec/specs/. -->

## Impact

- **Build & Packaging**: `manifest.json`, `Dockerfile`, `server/dev/test.Dockerfile`.
- **Server Configs**: `config/server.cfg`, `config/addons/amxmodx/configs/maps/{35hp_2,he_glass,prefix_aim}.cfg`, `.env.example`, `docker-compose.yml`.
- **Go Supervisor & API (`server/`)**: `state.go`, `main.go`, `bootstrap.go`, `server.go`, `api.go`, plus unit tests (`bootstrap_test.go`, `proto_test.go`) and test double (`dev/fakehlds/main.go`, `dev/e2e.js`).
- **HLDS Web UI (`server/static/`)**: `index.html`, `app.js`, `valve.css`.
- **Documentation**: `README.md` (including `The Unlicense` provenance entry and a note to disable bots manually on `surf_*` maps), `server/README.md`.
