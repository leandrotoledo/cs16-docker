# cs16-docker

A self-contained, batteries-included **Counter-Strike 1.6** dedicated server in Docker, designed for 4–8 player LAN games.

Includes **ReHLDS**, **Metamod-R**, **AMX Mod X**, **YaPB** (zero-maintenance CPU bots with automatic custom-map navigation), **Advanced Quake Sounds** (compiled from source with classic announcer WAVs), a curated **two-tier community map pack** with build-time BSP v30 checks, automatic **per-map gameplay configs with clean teardown**, an integrated **2003 HLDS web UI**, and a built-in read-only **FastDL HTTP server** — all in a single container with zero manual post-install steps.

Inspired by the structure and operational discipline of [JamesIves/hlds-docker](https://github.com/JamesIves/hlds-docker) (MIT), narrowed exclusively to Counter-Strike 1.6 (`cstrike`).

---

## Quick Start

```bash
git clone https://github.com/leandrotoledo/cs16-docker.git
cd cs16-docker
docker compose up
```

The first run builds the image locally (fetching Valve HLDS via SteamCMD plus all pinned assets from [`manifest.json`](manifest.json) and staging compressed FastDL files) and starts a single container (`cs16-server`):

- **27015** (UDP/TCP) — Counter-Strike 1.6 game server (ReHLDS)
- **8027** (TCP) — Integrated 2003 HLDS web UI (`127.0.0.1` by default, passwordless on localhost)
- **8080** (TCP) — Built-in read-only FastDL HTTP server serving `/cstrike/` (set `FASTDL_PORT=0` to disable)

To configure your LAN IP for fast HTTP map downloads, set an RCON password, or add AMX Mod X admins:

```bash
cp .env.example .env
# Edit .env:
#   RCON_PASSWORD=your-password
#   AMXX_ADMIN_STEAMID=STEAM_0:1:12345678
#   FASTDL_URL=http://<server-lan-ip>:8080/cstrike/
docker compose up -d
```

Players on the same LAN will see the server in the CS 1.6 **LAN** server browser tab, or can connect via console (`~`):

```text
connect <server-lan-ip>:27015
```

---

## Licensing & Asset Provenance

The licensing boundary is the first design constraint of this repository. **No proprietary binaries, third-party game audio, or community map files are committed to Git.** Only the Dockerfile, helper scripts, `manifest.json`, and plain-text server configs live in this repository (licensed under [MIT](LICENSE)). Everything else is downloaded and SHA-256 verified at `docker build` time.

> [!IMPORTANT]
> **Do not push a built `cs16-docker` image to a public container registry.**
> The locally built image contains Valve's HLDS binaries, proprietary Quake/UT announcer WAVs, and community maps whose licenses prohibit public redistribution. Build the image locally from this repository for personal/LAN hosting.

### Licensing Breakdown by Component

| Component | Source | License (Verified) | How It Is Handled |
| :--- | :--- | :--- | :--- |
| **cs16-docker** (Dockerfile, scripts, configs, docs) | This repo | **MIT** | Committed in this repository. |
| **Valve HLDS & CS 1.6 assets** (`app 90`, `mod cstrike`, `-beta steam_legacy`) | SteamCMD (Valve) | **Proprietary** ([Steam Subscriber Agreement](https://store.steampowered.com/subscriber_agreement/)) | Never committed. Fetched at build time via SteamCMD (`+app_set_config 90 mod cstrike +app_update 90 -beta steam_legacy validate`). |
| **ReHLDS** (`3.15.0.896`) | [rehlds/ReHLDS](https://github.com/rehlds/ReHLDS) | **MIT** (transitioned from GPL-3.0 in July 2025; see upstream `LICENSE-TRANSITION.md`) | Downloaded at build time with SHA-256 verification. |
| **ReGameDLL_CS** (`5.30.0.814`) | [rehlds/ReGameDLL_CS](https://github.com/rehlds/ReGameDLL_CS) | **MIT** | Downloaded at build time with SHA-256 verification; replaces `cstrike/dlls/cs.so`. |
| **Metamod-R** (`1.3.0.149`) | [rehlds/Metamod-R](https://github.com/rehlds/Metamod-R) | **GPL-3.0-only** | Downloaded at build time with SHA-256 verification. |
| **AMX Mod X** (`1.9.0.5303`, base + cstrike) | [alliedmodders/amxmodx](https://github.com/alliedmodders/amxmodx) | **GPL-3.0-or-later with two special exceptions** (see details below) | Downloaded at build time with SHA-256 verification. |
| **YaPB** (`4.4.957`) + **YaPB Graph DB** | [yapb/yapb](https://github.com/yapb/yapb) · [yapb/graph](https://github.com/yapb/graph) | **The Unlicense** (public domain) | Downloaded at build time with SHA-256 verification; custom-map graphs downloaded on demand or auto-analyzed and cached in `/data/yapb/data`. |
| **Advanced Quake Sounds plugin** (`AQS.sma` + `AQS.ini`, v8.3) | [ClaudiuHKS/AdvancedQuakeSounds](https://github.com/ClaudiuHKS/AdvancedQuakeSounds) | **MIT** | Pawn source downloaded at build time (commit-pinned + SHA-256) and compiled via `amxxpc` into `AQS.amxx`. |
| **Quake / UT announcer WAVs** (`sound.zip`) | [ClaudiuHKS/AdvancedQuakeSounds](https://github.com/ClaudiuHKS/AdvancedQuakeSounds) | **Proprietary third-party audio** (id Software *Quake III Arena* & Epic Games *Unreal Tournament* 1999) | Never committed. Downloaded at build time (commit-pinned + SHA-256). |
| **Curated community map pack** (12 maps + WADs/skyboxes/sounds) | [GameBanana](https://gamebanana.com/) (see [`manifest.json`](manifest.json)) | **Unstated original license** (most submissions tagged `CC-BY-NC-ND-4.0`) | Never committed. Downloaded at build time (URL + SHA-256 + BSP/WAD verification). |

### Notes on Specific Licensing Findings

1. **AMX Mod X (`public/licenses/LICENSE.txt`)**: GitHub's license detector reports no single SPDX identifier for `alliedmodders/amxmodx` because its `public/licenses/LICENSE.txt` (`VERSION: AUGUST-04-2014`) is **GPL-3.0-or-later with two explicit exceptions**:
   - A **linking exception** granting permission to link AMX Mod X with the Half-Life Game Engine ("HL Engine") and Modified Game Libraries ("MODs") built with the Half-Life 1 SDK.
   - A **derivative-works dual-licensing exception** permitting Pawn/AMX Mod X plugins and modules to be licensed under GPL-2.0-or-later (plus backward compatibility for pre-August-2014 GPL-2.0-only works).
   - Third-party components noted in `public/licenses/ACKNOWLEDGEMENTS.txt` carry their own permissive licenses: Pawn Abstract Machine & Compiler (ITB CompuPhase zlib-style license), `zlib` (zlib license), and `PCRE` (BSD-3-Clause).
2. **Quake Sounds — Plugin vs. Audio**: `quake_sounds.amxx` is not part of `alliedmodders/amxmodx`. We source **Advanced Quake Sounds** (`AQS.sma`, AlliedModders thread `#152034`) from [ClaudiuHKS/AdvancedQuakeSounds](https://github.com/ClaudiuHKS/AdvancedQuakeSounds) (MIT) and compile it from source inside the Docker build with `amxxpc`. Although that GitHub repo has a top-level MIT `LICENSE` file covering the Pawn plugin code, the bundled announcer `.wav` files are proprietary voice clips from **id Software's *Quake III Arena*** and **Epic Games' *Unreal Tournament* (1999)**, so the audio archive is never vendored here and is fetched only at build time from a checksummed URL.
3. **Community Maps**: Iconic 2000–2006 CS 1.6 maps were released by community mappers before standard open-source licensing was common. GameBanana attaches a default `CC-BY-NC-ND-4.0` notice to most submissions, which typically reflects the platform default chosen by re-uploaders rather than a verified grant from the original mapper. Fetching them at build time via [`manifest.json`](manifest.json) keeps the repo clean and avoids bloating Git history with binary `.bsp`/`.wad` files.

---

## Why ReHLDS Instead of Stock HLDS?

**Verdict: ReHLDS (`3.15.0.896`) on top of SteamCMD `-beta steam_legacy` is a strictly better base than stock HLDS for a modern CS 1.6 server.**

- **25th Anniversary HLDS compatibility issues**: Valve's November 2023 25th Anniversary HLDS update rebuilt `engine_i486.so` and `cs.so`, breaking AMX Mod X memory signatures/offsets ([alliedmodders/amxmodx#1086](https://github.com/alliedmodders/amxmodx/issues/1086)). Meanwhile, Valve's pre-anniversary `-beta steam_legacy` branch is frozen at build 8684 with unpatched crashes and network DoS bugs.
- **Active maintenance, security, and performance**: [rehlds/ReHLDS](https://github.com/rehlds/ReHLDS) (MIT since July 2025) replaces `engine_i486.so` on `-beta steam_legacy` with bug fixes, netchan/bzip2/dlfile exploit mitigations, SSE optimizations, precache inspection (`rescount`, `reslist`), and `sv_rehlds_force_dlmax 1` (fast in-band fallback downloads when FastDL isn't set).
- **Recommended by Metamod-R**: [rehlds/Metamod-R](https://github.com/rehlds/Metamod-R) explicitly recommends ReHLDS (`API 3.1+`).
- **Modern client compatibility**: Current Steam CS 1.6 clients (including the 25th Anniversary client, Protocol 48) connect to ReHLDS natively.

**Trade-offs:**
- Requires SteamCMD's `-beta steam_legacy` branch rather than the default public HLDS branch.
- Still requires SteamCMD at build time for `cstrike/dlls/cs.so`, stock maps, models, sprites, WADs, sounds, and `steamclient.so`.
- Not binary-compatible with legacy signature-scanning modules such as Orpheu (not needed here; `AQS.sma` uses AMX Mod X 1.9's native `get_gamerules_float`).

---

## Curated Two-Tier Map Pack & Dependency Verification

Downloading a bare `.bsp` is rarely enough in GoldSrc: maps can reference external `.wad` texture archives, custom 6-face skybox `.tga` textures, custom `.wav` sounds, `.spr` sprites, or `.mdl` models that Valve's base game does not ship (e.g., `fy_iceworld` needs `lv_marble` from `de_vegas.wad`, which is missing from Steam's CS 1.6 install; `fy_snow` ships 6 `snow*.tga` skybox files and `tk_windStreet.wav`; `fy_pool_day` needs `sound/ambience/sprayer.wav`).

### How `manifest.json` + `fetch_assets.py` Enforce Completeness

1. Every map entry in [`manifest.json`](manifest.json) (schema v2) models both its `.bsp` and its explicit `dependencies` array (supporting both bundled archive dependencies and separately fetched external dependencies with independent URL, SHA-256, and license).
2. [`scripts/fetch_assets.py`](scripts/fetch_assets.py) downloads and SHA-256 verifies every asset, checks every declared dependency exists on disk, rejects non-GoldSrc BSP v30 maps (including Source Engine `VBSP`), generates `maps/<mapname>.res` for custom non-stock dependencies, and stages public FastDL assets (+ `.bz2`) — aborting `docker build` loudly on any dead link or checksum mismatch.

### Tier 1 — Default 4–8 Player LAN Rotation ([`config/mapcycle.txt`](config/mapcycle.txt))

| Map | Dependencies | Per-Map Rules | Notes |
| :--- | :--- | :--- | :--- |
| `fy_iceworld` | `de_vegas.wad` (`lv_marble`) | `mp_freezetime 0`, `mp_roundtime 1.75` (`prefix_fy.cfg`) | Classic Fight Yard arena. |
| `fy_snow` | `gfx/env/snow*.tga`, `sound/de_torn/tk_windStreet.wav`, `maps/fy_snow.res` | `mp_freezetime 0`, `mp_roundtime 1.75` (`prefix_fy.cfg`) | Classic winter Fight Yard arena. |
| `awp_map` | Stock `halflife.wad` | AWP + Knife only, `mp_freezetime 0`, `mp_roundtime 1.75` | Map lacks weapon-strip entities; ReGameDLL_CS strips pistols and disables buying (`mp_buytime 0`). |
| `scoutzknivez` | All 25 textures embedded in BSP | `sv_gravity 400`, Scout + Knife only, `mp_freezetime 0` | Low-gravity Scout arena. |
| `35hp_2` | 10 embedded + stock `halflife.wad`/`decals.wad` | Knife only, `mp_freezetime 0`, `mp_roundtime 1.75` | **Sets 35 HP natively via map entities** (`trigger_multiple` → `game_player_hurt dmg=65`); server does not override HP. |
| `he_glass` | Stock `cstrike.wad`/`halflife.wad`/`decals.wad` | HE Grenade + Knife only, `mp_freezetime 0`, `mp_roundtime 1.75` | Strips default pistols so players break the glass with grenades and knives. |
| `cs_deagle5` | Stock `cstrike.wad`/`halflife.wad`/`decals.wad` | Deagle + Knife only, `mp_freezetime 0`, `mp_roundtime 1.75` | Classic Desert Eagle arena. |
| `aim_map` | Stock WADs | `mp_freezetime 0`, `mp_roundtime 1.75`, **instant respawn (1.5s)** | Floor AK/M4/AWP rifles (`prefix_aim.cfg`). |
| `aim_texture` | All 3 dev textures (`orange`, `grey`, `aaatrigger`) embedded | `mp_freezetime 0`, `mp_roundtime 1.75`, **instant respawn (1.5s)** + auto AK47/M4A1/Deagle | GoldSrc CS 1.6 counterpart to CS:S `aim_ag_texture2` (see note below). |

> [!NOTE]
> **Why `aim_texture` instead of `aim_ag_texture2`?**
> `aim_ag_texture2` (`gamebanana.com/mods/105436`) is a **Counter-Strike: Source** map compiled as Source Engine **VBSP v19** (`magic = "VBSP"`), not GoldSrc BSP v30 — there is no canonical GoldSrc CS 1.6 `aim_ag_texture2.bsp`, and ReHLDS rejects Source VBSP files on load (as does [`scripts/fetch_assets.py`](scripts/fetch_assets.py) at build time). We include its native GoldSrc CS 1.6 counterpart **`aim_texture`** (`gamebanana.com/mods/94997`, BSP v30, orange/grey dev-texture aim arena) in Tier 1.

### Tier 2 — Installed Specialty & Classic Maps (via `amx_mapmenu` / `rcon changelevel`)

| Map | Dependencies | Per-Map Rules | Notes |
| :--- | :--- | :--- | :--- |
| `de_rats` | `de_rats.wad`, `overviews/de_rats.{bmp,txt}` | Default CS 1.6 defusal rules | Giant-kitchen bomb defusal classic. |
| `fy_pool_day` | `sound/ambience/sprayer.wav` | `mp_freezetime 0`, `mp_roundtime 1.75` (`prefix_fy.cfg`) | Indoor swimming pool Fight Yard. |
| `surf_ski_2` | 9 embedded + stock `halflife.wad` | `sv_airaccelerate 100`, `mp_freezetime 0`, `mp_roundtime 5.0` (`prefix_surf.cfg`) | Iconic CS 1.6 surf map. |

Plus stock Valve anchors (`de_dust2`, `de_inferno`, `de_nuke` in default rotation; `cs_italy`, `de_aztec` in `maps.ini`).

---

## Per-Map Configs & Clean Teardown

### Verified Finding: Does GoldSrc Execute `maps/<mapname>.cfg`?

**No — verified directly on ReHLDS `3.15.0.896` + `cs.so`.**
Inspecting both `engine_i486.so` and `cstrike/dlls/cs.so` (and testing live `changelevel` transitions with probe files) confirms that GoldSrc/ReHLDS/ReGameDLL_CS does **not** natively execute `cstrike/maps/<mapname>.cfg`. Only `autoexec.cfg`, `server.cfg`, and `mapchangecfgfile` are native engine config hooks.

Instead, **AMX Mod X** (`amxmodx_mm_i386.so` / `admin.amxx`) natively supports per-map configs under `cstrike/addons/amxmodx/configs/maps/`:
1. `prefix_<prefix>.cfg` (e.g., `prefix_fy.cfg`, `prefix_aim.cfg`, `prefix_surf.cfg`)
2. `<mapname>.cfg` (e.g., `scoutzknivez.cfg`, `awp_map.cfg`, `cs_deagle5.cfg`, `he_glass.cfg`, `35hp_2.cfg`, `aim_texture.cfg`)

### How Teardown + Native Map Modes Work Together

Without teardown, loading `scoutzknivez` (`sv_gravity 400`) or `surf_ski_2` (`sv_airaccelerate 100`) would leave broken physics behind on `de_dust2`. Conversely, AMX Mod X's built-in `delayed_load` waits **6.1 seconds** after map start before running `configs/maps/*.cfg`.

`cs16-docker` handles both cleanly using native engine/GameDLL features:

1. **Teardown (`mapchangecfgfile "server.cfg"`)**: ReHLDS re-executes [`config/server.cfg`](config/server.cfg) on **every** map change, resetting `sv_gravity 800`, `sv_airaccelerate 10`, `mp_freezetime 3`, `mp_roundtime 2.0`, `mp_startmoney 800`, `mp_buytime 0.5`, `mp_t_default_weapons_*`, `mp_ct_default_weapons_*`, `mp_t_default_grenades`, `mp_ct_default_grenades`, `mp_free_armor 0`, and `mp_forcerespawn 0`.
2. **Per-Map Override (`admin.amxx` + ReGameDLL_CS)**: Stock AMX Mod X executes `configs/maps/prefix_<prefix>.cfg` and `configs/maps/<mapname>.cfg`, using ReGameDLL_CS cvars (`mp_t_default_weapons_*`, `mp_ct_default_weapons_*`, `mp_t_default_grenades`, `mp_free_armor`, `mp_buytime 0`, `mp_forcerespawn`) plus `sv_restart 1` on loadout/physics-critical maps so Round 1 restarts cleanly with the new rules.

All per-map `.cfg` files live in [`config/addons/amxmodx/configs/maps/`](config/addons/amxmodx/configs/maps/) and can be edited without rebuilding.

---

## FastDL HTTP Downloads (`sv_downloadurl`)

In-band GoldSrc file transfer (`sv_allowdownload 1`) is throttled by the engine's UDP netchan (even with ReHLDS's `sv_rehlds_force_dlmax 1`). Serving custom maps, WADs, skyboxes, and Quake WAVs over HTTP (`sv_downloadurl`) cuts map switches from minutes to a fraction of a second.

### Built-in Read-Only FastDL Listener

[`cs16-server`](server/fastdl.go) runs a dedicated, isolated `http.Server` on `0.0.0.0:${FASTDL_PORT:-8080}` (completely separate from the `:8027` admin web UI):
- **Single-container simplicity**: No nginx sidecar, no `fastdl_data` volume, and no startup file copy.
- **Strict secret isolation**: Serves `GET`/`HEAD` requests under `/cstrike/` only for allowlisted public client extensions (`.bsp`, `.wad`, `.wav`, `.tga`, `.spr`, `.mdl`, `.bmp`, `.res`, plus `.bz2` variants) from `/config` (user-added maps, checked first) and `/opt/steam/fastdl` (build-staged manifest assets + `.bz2` copies). Requests for `.cfg`, `.ini`, `addons/`, dotfiles, directories, path traversal, or `/api/*` all return `404`.
- **Instant user maps**: Dropping a new `.bsp` or `.wad` into `./config/` makes it immediately downloadable over FastDL without restarting.

### Enabling FastDL for Your LAN or Pointing at Your Own Host

> [!IMPORTANT]
> `sv_downloadurl` is evaluated **by each player's CS 1.6 client**, not by the server. Never set it to `http://localhost:...` for a LAN party (friends would query their own PCs). Also note that CS 1.6's legacy HTTP client requires plain **`http://`** (not `https://`) and a trailing `/`.

- **Using the built-in FastDL server on LAN**: set `FASTDL_URL` in `.env` to your Docker host's LAN IP:
  ```env
  FASTDL_PORT=8080
  FASTDL_URL=http://192.168.1.50:8080/cstrike/
  ```
- **Pointing at your own external HTTP server / reverse proxy / S3 bucket**: copy the staged files out (`docker compose cp cs16:/opt/steam/fastdl/. ./my-fastdl-cstrike/`), upload them to your HTTP host under `/cstrike/`, set `FASTDL_PORT=0` to disable the built-in listener, and set:
  ```env
  FASTDL_PORT=0
  FASTDL_URL=http://maps.example.com/cstrike/
  ```
- **Default fallback**: if `FASTDL_URL` is left empty, `sv_downloadurl` is `""` and clients download cleanly in-band via `sv_allowdownload 1` + `sv_rehlds_force_dlmax 1`.

---

## Ports

| Port | Protocol | Purpose |
| :--- | :--- | :--- |
| `27015` | **UDP** | Primary CS 1.6 gameplay traffic, A2S server browser queries, and GoldSrc UDP RCON. |
| `27015` | **TCP** | TCP HLDS/RCON compatibility. |
| `8080` | **TCP** | Built-in read-only FastDL HTTP server serving `/cstrike/` (configurable via `FASTDL_PORT`; set `0` to disable). |
| `8027` | **TCP** | Integrated 2003 HLDS web UI (`cs16-server`), published on `WEB_BIND` (default `127.0.0.1`; LAN addresses only). |
| `26900` | **UDP** | *(Optional)* Steam/VAC communication. Commented out in `docker-compose.yml` for LAN play (`SV_LAN=1`); uncomment if hosting on the internet (`SV_LAN=0`). |

---

## Adding an AMX Mod X Admin

### Option 1: Environment Variable (Recommended)

Set `AMXX_ADMIN_STEAMID` (and/or `AMXX_ADMIN_IP`) in `.env` or `docker-compose.yml`, then restart:

```env
AMXX_ADMIN_STEAMID=STEAM_0:1:12345678
# Comma-separated for multiple admins:
# AMXX_ADMIN_STEAMID=STEAM_0:1:12345678,STEAM_0:0:87654321
# Or grant admin by LAN IP:
# AMXX_ADMIN_IP=192.168.1.50
```

Find your SteamID by joining the server, opening the console (`~`), and running `status`. Once configured, open the admin menu with `amxmodmenu` (or `bind "=" "amxmodmenu"`).

### Option 2: Direct `users.ini` Edit (No Rebuild Required)

Edit [`config/addons/amxmodx/configs/users.ini`](config/addons/amxmodx/configs/users.ini) and restart (or run `rcon amx_reloadadmins`):

```ini
"STEAM_0:1:12345678" "" "abcdefghijklmnopqrstuv" "ce"
```

---

## Customizing Without Rebuilding (`./config`)

`docker-compose.yml` bind-mounts `./config` into `/config` (read-only). On startup, [`server/bootstrap.go`](server/bootstrap.go) overlays `./config/` onto `/opt/steam/hlds/cstrike/`, and [`server/fastdl.go`](server/fastdl.go) serves any user-added maps/WADs/sounds directly over FastDL.

- **Gameplay defaults**: edit [`config/server.cfg`](config/server.cfg) and restart (`docker compose restart cs16`).
- **Per-map settings**: edit or add files under [`config/addons/amxmodx/configs/maps/`](config/addons/amxmodx/configs/maps/).
- **Map rotation**: edit [`config/mapcycle.txt`](config/mapcycle.txt) and [`config/addons/amxmodx/configs/maps.ini`](config/addons/amxmodx/configs/maps.ini).
- **AMX Mod X plugins**: drop `.amxx` files into `config/addons/amxmodx/plugins/`, enable in [`config/addons/amxmodx/configs/plugins.ini`](config/addons/amxmodx/configs/plugins.ini), and restart.
- **Quake Sounds (`AQS.ini`)**: copy out the default config with `docker compose cp cs16:/opt/steam/hlds/cstrike/addons/amxmodx/configs/AQS.ini config/addons/amxmodx/configs/AQS.ini` and edit. Players can also toggle sounds in chat with `/sounds`.

---

## Environment Variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `SERVER_NAME` | `CS 1.6 LAN Server` | Server hostname shown in the server browser. |
| `MAX_PLAYERS` | `10` | Maximum player slots (sized for 4–8 LAN players with headroom). |
| `START_MAP` | `de_dust2` | Initial map loaded on startup. |
| `PORT` | `27015` | UDP/TCP game server port. |
| `SV_LAN` | `1` | `1` for LAN play, `0` for internet play. |
| `RCON_PASSWORD` | `changeme` | RCON password (warns on startup if left as `changeme`). |
| `RCON_PASSWORD_FILE` | *(empty)* | Optional path to a mounted secret file containing the RCON password. |
| `SV_PASSWORD` | *(empty)* | Optional server join password. |
| `FASTDL_PORT` | `8080` | Port for the built-in read-only FastDL HTTP server (`0` disables it). |
| `FASTDL_URL` | *(empty)* | HTTP `sv_downloadurl` sent to clients (e.g. `http://192.168.1.50:8080/cstrike/`). |
| `AMXX_ADMIN_STEAMID` | *(empty)* | Comma-separated SteamID(s) granted AMX Mod X admin (`ce` flags). |
| `AMXX_ADMIN_IP` | *(empty)* | Comma-separated LAN IP(s) granted AMX Mod X admin (`de` flags). |
| `AMXX_ADMIN_FLAGS` | `abcdefghijklmnopqrstuv` | AMX Mod X access flags for env-configured admins. |
| `EXTRA_ARGS` | *(empty)* | Extra `hlds_run` flags (e.g. `-pingboost 2`). |
| `BOTS_ENABLED` | `0` | Pre-fills **Enable Bots (CPU players)** on first boot (`0` = off, `1` = on). |
| `BOT_QUOTA_MODE` | `fill` | `fill` (keep `BOT_QUOTA` total players) or `normal` (fixed bot count). |
| `BOT_QUOTA` | `8` | Target player count (`fill`) or bot count (`normal`), `1`–`32`. |
| `BOT_DIFFICULTY` | `2` | YaPB skill tier: `0` Beginner, `1` Easy, `2` Normal, `3` Hard, `4` Expert. |
| `BOT_JOIN_AFTER_PLAYER` | `1` | `1` waits for a human player before bots join; `0` populates an empty server. |
| `WEB_BIND` | `127.0.0.1` | Host address the web UI is published on (loopback or a LAN IP; public IPs refused). |
| `WEB_PORT` | `8027` | Port for the integrated 2003 HLDS web UI. |
| `WEB_PASSWORD` | *(empty)* | Optional on `127.0.0.1` (no login prompt); required (8+ chars) for any non-loopback `WEB_BIND`. See [`server/README.md`](server/README.md). |

---

## CPU Players / Bots (`YaPB`)

[**YaPB**](https://github.com/yapb/yapb) (`4.4.957`, public domain) is installed via Metamod-R and **disabled by default** (`yb_quota "0"`). Enable and tune bots from the **Start Dedicated Server** dialog or live mid-match from the **Bots** tab in the Web UI (fill vs. fixed count, target players, difficulty `Beginner`–`Expert`, and wait-for-human-player).

- **Zero-maintenance custom map navigation**: YaPB ships 47 stock map graphs, automatically downloads graphs for 9,700+ community maps from `yapb.jeefo.net` on first load (covering 11 of the 12 bundled custom maps), and automatically flood-fill analyzes any unknown or offline custom map (`yb_graph_analyze_auto_start "1"`). All downloaded and generated `.graph` files are cached in `/data/yapb/data/graph/` across container restarts, with outbound telemetry disabled (`yb_graph_auto_collect_db "0"`).
- **Specialty map awareness**: bots automatically receive restricted loadouts and instant respawn from ReGameDLL_CS per-map cvars, plus per-map behavior hints on `35hp_2` (knife-only), `he_glass` (grenadier mode), and `aim_*` (instant respawn), torn down cleanly by [`config/server.cfg`](config/server.cfg) on map change.
- **Surf maps (`surf_*`)**: CS 1.6 bots cannot air-strafe surf ramps, and the server intentionally does not alter your bot setting automatically on `surf_*` maps — uncheck **Enable Bots** on the **Bots** tab when switching to `surf_ski_2`.

---

## Integrated Web UI (`cs16-server`)

The container runs **cs16-server**, a single static Go binary that supervises HLDS and serves a 2003 HLDS-style web UI. From its *Start Dedicated Server* dialog and tabbed console you start and stop HLDS, change map, enable/tune CPU bots, watch the live console, send commands, kick players, and manage bans.

By default (`docker compose up -d`), the UI listens on `http://127.0.0.1:8027/` with no login prompt on localhost, waiting on the *Start Dedicated Server* dialog. To reach it from other PCs on your LAN, set your LAN IP and a password in `.env`:

```env
WEB_BIND=192.168.1.50
WEB_PASSWORD=pick-a-long-password
```

> [!WARNING]
> The page holds the RCON password and can start/stop the server. It refuses public `WEB_BIND` addresses and refuses non-loopback addresses without `WEB_PASSWORD`. See [`server/README.md`](server/README.md) for the security model and the GoldSrc details (UDP RCON, the `logaddress_add` event feed, and why `STEAM_ID_LAN` players are banned by IP).

---

## Verifying the Running Server

Check the container is healthy (`A2S_INFO` UDP check on `:27015`, FastDL `/healthz` on `:8080`):

```bash
docker compose ps
```

Inspect active engine, GameDLL, mods, plugins, and bots via RCON:

```text
version             # ReHLDS 3.15.0.896-dev
game version        # ReGameDLL_CS 5.30.0.814
meta list           # AMX Mod X & YaPB — RUN
amxx plugins        # AQS.amxx & core admin plugins — running
yb status           # YaPB version, active graph status, and bot quota
amx_reloadadmins    # Reloads and prints configured admin count
```

---

## Development with Agents

Changes are driven by an issue-to-PR agent pipeline: open an issue with the **Task** template and Claude triages it (`.agents/analyst`), implements it on `agent/issue-<n>` as a **Draft PR** (`.agents/builder`), then reviews and verifies it (`.agents/reviewer`, `.agents/verifier`), auto-fixing up to twice before marking it **Ready for Review**. The only human step is the merge. Rules for agents live in [`AGENTS.md`](AGENTS.md); tool permissions (including the test runner) live in [`.claude/settings.json`](.claude/settings.json).

One-time setup: install the [Claude GitHub App](https://github.com/apps/claude), add one Actions secret, either `CLAUDE_CODE_OAUTH_TOKEN` (a Claude Pro/Max subscription token from `claude setup-token`) or `ANTHROPIC_API_KEY` (pay-as-you-go API key), optionally plus a `GH_TOKEN` PAT, and protect `main` by requiring a pull request and the `ci` check. Locally, run `prek install` so the same checks (`gofmt`, `go vet`, file hygiene) run on every commit; tests are `cd server && go test ./...`.

Issues from outside contributors never start the pipeline on their own: a maintainer hands one over by commenting with `@claude`.
