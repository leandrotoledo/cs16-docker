# Design

## Context

See `proposal.md` for motivation. Following PR #6, `cs16-docker` runs as a single container supervised by `/usr/local/bin/cs16-server` (Go stdlib binary):
- Third-party binaries, audio, and community maps are declared in `manifest.json`, verified by SHA-256 via `scripts/fetch_assets.py` at image build time, and never vendored into Git.
- `cstrike/liblist.gam` loads Metamod-R (`metamod_i386.so`), which loads AMX Mod X (`amxmodx_mm_i386.so`) on top of Valve's stock `-beta steam_legacy` `cstrike/dlls/cs.so` and ReHLDS.
- `config/server.cfg` runs on initial map load and on every level change (`mapchangecfgfile "server.cfg"`), tearing down per-map overrides before `plugins/cs16_mapmodes.sma` executes `addons/amxmodx/configs/maps/{prefix_<prefix>,<mapname>}.cfg` 0.5s into `plugin_cfg()`.
- `/config` is mounted read-only, while `/data` is the sole writable persistent volume (storing `/data/state.json`).

## Goals / Non-Goals

**Goals:**
- Ship an unmodified, SHA-256-pinned bot plugin that works out of the box across stock, bundled custom, and user-added custom maps without manual waypoint creation.
- Guarantee clean state transitions between "Bots Disabled" and "Bots Enabled" across initial boot, live RCON edits, `changelevel`, and container restarts.
- Provide an authentic 2003 Valve VGUI2 UX in both the **Start Dedicated Server** dialog and a live **Bots** tab while keeping the default dialog compact when bots are off.

**Non-Goals:**
- Forking, patching, or compiling YaPB from source.
- Replacing Valve's stock `cstrike/dlls/cs.so` with `ReGameDLL_CS` or bundling Condition Zero's proprietary `bot_profiles.zip`.
- Automatically disabling, kicking, or freezing bots on `surf_*` maps on the user's behalf (`prefix_surf.cfg` remains untouched).
- Exposing all ~60 raw `yb_*` cvars in custom UI widgets (advanced tuning remains available via the **Console** tab or `./config`).

## Decisions

### 1. Bot Engine: Prebuilt YaPB `4.4.957` via Metamod-R
- **Choice**: Download official `yapb-4.4.957-linux.tar.xz` (`sha256: 8c095ac89b9b2ccc70a66a71d608e1a570b5268c57c6083ced8c06161533a4b1`, `The Unlicense`) in `manifest.json`, extract into `cstrike`, and append `linux addons/yapb/bin/yapb.so` to `cstrike/addons/metamod/plugins.ini`.
- **Why over ReGameDLL_CS `zBot`**:
  1. `ReGameDLL_CS` registers zBots under entity class `"bot"` (`LINK_ENTITY_TO_CLASS(bot, CCSBot, ...)`), so `RegisterHam(Ham_Spawn, "player", ...)` and `Ham_Killed` in `cs16_mapmodes.sma` do not fire for zBots without patching AMXX plugins — breaking weapon stripping on `awp_map`/`he_glass`/`35hp_2` and instant respawn on `aim_*`. YaPB uses standard `"player"` fakeclient entities, so `cs16_mapmodes.sma` and `AQS.sma` work unmodified.
  2. YaPB combines 47 bundled stock `.graph` files, automatic on-demand HTTP graph downloads from `yapb.jeefo.net` (9,700+ maps, covering 11 of our 12 bundled custom maps), and an automatic time-sliced flood-fill analyzer (`yb_graph_analyze_auto_start "1"`, `yb_graph_analyze_auto_save "1"`) for unknown or offline custom maps (such as `aim_texture`). `zBot` lacks a cloud `.nav` database and blocks frames for 500 ms during `.nav` learning.
  3. YaPB and its graph database are public domain (`The Unlicense`), whereas `zBot` on CS 1.6 requires Valve's Condition Zero `bot_profiles.zip` assets.
- **Why `4.4.957` over `continuous` or `CS-EBOT` / `POD-Bot MM`**: `4.4.957` is an immutable versioned release suitable for `manifest.json` SHA-256 pinning (unlike rolling `continuous`), whereas `POD-Bot MM` has no auto-analyzer/cloud DB and `CS-EBOT` targets Zombie Plague/Escape rather than classic CS 1.6.

### 2. Config Execution Order: `yb_quota "0"` in `yapb.cfg` + `exec bots.cfg` in `server.cfg`
- **Choice**: At image build time, patch `cstrike/addons/yapb/conf/yapb.cfg` so `yb_quota` is `"0"`, `yb_graph_auto_collect_db` is `"0"`, and `yb_ignore_cvars_on_changelevel` includes `"yb_quota,yb_quota_mode,yb_difficulty,yb_join_after_player,yb_autovacate"`. Have `cs16-server` write `cstrike/bots.cfg` (mirrored after `banned.cfg`/`listip.cfg`) and execute `exec bots.cfg` from `config/server.cfg`.
- **Rationale**: In YaPB's `ServerActivate` (`src/engine.cpp` -> `src/config.cpp`), `yapb.cfg` runs *after* `autoexec.cfg` and *before* `server.cfg`. Moreover, on `changelevel`, YaPB's `loadMainConfig(false)` overwrites `yb_quota` with `yapb.cfg`'s value whenever runtime `yb_quota <= 0` — meaning leaving `yb_quota "9"` in `yapb.cfg` would resurrect 9 bots on every map change even after setting `yb_quota 0` in `autoexec.cfg` or RCON. Setting `yb_quota "0"` in `yapb.cfg` and executing `bots.cfg` from `server.cfg` eliminates both races.
- **Generated `cstrike/bots.cfg`**:
  - When `BotsEnabled == false`: `yb_quota "0"`
  - When `BotsEnabled == true`: `yb_autovacate "1"`, `yb_kick_after_player_connect "1"`, `yb_quota_mode "<fill|normal>"`, `yb_difficulty "<0..4>"`, `yb_join_after_player "<0|1>"`, `yb_quota "<1..32>"`.

### 3. Persistent Graph Storage via `/data/yapb/data`
- **Choice**: During `bootstrapContainer` (`server/bootstrap.go`), if `cstrike/addons/yapb/data` exists and is not already a symlink, seed `/data/yapb/data` with any files not yet present in `/data/yapb/data` (preserving existing downloaded or auto-analyzed `.graph` files and learned `train/` data), then replace `cstrike/addons/yapb/data` with a symlink to `/data/yapb/data`.
- **Rationale**: `/opt/steam/hlds` is recreated on container rebuilds and `/config` is mounted `:ro`. Symlinking `addons/yapb/data` into `/data` persists downloaded and auto-analyzed custom map graphs with zero user maintenance while remaining invisible to FastDL (`addons/` and `.graph` are already excluded by `isFastDLAsset` and `server/fastdl.go`).

### 4. Backward-Compatible `Settings` Schema & Live `POST /api/bots` Endpoint
- **Choice**: Add `BotsEnabled bool`, `BotQuotaMode string`, `BotQuota int`, `BotDifficulty int`, and `BotWaitForPlayer bool` to `Settings` in `server/state.go`. When loading `state.json` in `OpenStore`, detect pre-feature state files via `BotQuota == 0` (since valid `BotQuota` is `1..32` even when `BotsEnabled == false`) and populate defaults (`BotQuotaMode: "fill"`, `BotQuota: 8`, `BotDifficulty: 2`, `BotWaitForPlayer: true`) without flipping `BotsEnabled` on.
- **Live RCON synchronization (`POST /api/bots`)**: Accepts `{ botsEnabled, botQuotaMode, botQuota, botDifficulty, botWaitForPlayer }`, validates ranges, persists to `/data/state.json`, rewrites `cstrike/bots.cfg`, and — if `c.ready` is true — sends the `yb_*` commands over RCON immediately (plus `yb removebots` when `botsEnabled` becomes `false` so active bots leave without waiting for map change) followed by an asynchronous `refreshStatus()`.

### 5. HLDS Web UI Layout & Per-Map Mode Hints
- **Start Dedicated Server (`#start-form`)**: Add `#f-bots` (`Enable Bots (CPU players)`) below `#f-secure`. Checking it unhides `#start-bots` rows (`Bot Mode`, `Target players` / `Bot count` dynamic label, `Difficulty` `0..4`, and `Wait for a human player before joining`). When unchecked, the dialog maintains its exact `309px` compact footprint.
- **Running Server Window (`#running`)**: Add a 7th tab **Bots** (`Main · Configure · Bots · Statistics · Players · Bans · Console` — fits cleanly inside `.w-running { width: 620px; }`) containing the same controls and an **Apply** button.
- **Main & Players tabs**: Count active players with `authid === "BOT"` separately in the readouts (e.g. `2 / 10 (6 bots)` when bots are present) and disable `button[data-action=ban]` when the selected player row has `authid === "BOT"` (`Kick` stays enabled via `kick #<userid>`).
- **Per-map configs**: Reset `yb_jasonmode 0`, `yb_grenadier_mode 0`, `yb_csdm_mode 0` in `config/server.cfg`; set `yb_jasonmode 1` in `35hp_2.cfg`, `yb_grenadier_mode 1` in `he_glass.cfg`, and `yb_csdm_mode 1` in `prefix_aim.cfg`. Leave `prefix_surf.cfg` untouched.

## Risks / Trade-offs

- **[Custom map absent from `yapb.jeefo.net` or offline LAN]** → YaPB falls back to `yb_graph_analyze_auto_start "1"` + `yb_graph_analyze_fps "30.0"` on first map load and saves the generated `.graph` to `/data/yapb/data/graph/` so analysis only ever runs once per new map.
- **[Bots cannot air-strafe ramps on `surf_*` maps]** → Documented in `README.md`; per user direction, the server does not auto-disable bots on `surf_*` maps, and hosts can toggle bots off live from the **Bots** tab in two clicks.
- **[`kick #<userid>` on a single bot while `yb_quota > 0`]** → YaPB's quota manager will replenish a kicked bot to honor the active quota; the **Bots** tab status note clarifies that unchecking **Enable Bots** (or lowering the count) removes bots permanently.

## Migration Plan

1. Existing deployments upgrading the image retain `BotsEnabled = false` automatically whether starting from `.env` or from an existing `/data/state.json`.
2. Rolling back to a prior image leaves `/data/state.json` compatible (Go's `json.Unmarshal` ignores unknown `bot*` fields) and ignores `/data/yapb/`.
