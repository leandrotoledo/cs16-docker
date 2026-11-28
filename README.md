# cs16-docker

A self-contained, batteries-included **Counter-Strike 1.6** dedicated server in Docker, designed for 4–8 player LAN games.

Includes **ReHLDS**, **Metamod-R**, **AMX Mod X**, **Advanced Quake Sounds** (compiled from source with classic announcer WAVs), and a curated rotation of classic Valve and community maps (`fy_iceworld`, `awp_map`, `cs_deagle5`, `de_rats`, `35hp_2`, `fy_pool_day`, `aim_map`) — ready out of the box with zero manual post-install steps.

Inspired by the structure and operational discipline of [JamesIves/hlds-docker](https://github.com/JamesIves/hlds-docker) (MIT), narrowed exclusively to Counter-Strike 1.6 (`cstrike`).

---

## Quick Start

```bash
git clone https://github.com/leandrotoledo/cs16-docker.git
cd cs16-docker
docker compose up
```

The first run builds the image locally (fetching Valve HLDS via SteamCMD plus all pinned assets from [`manifest.json`](manifest.json)) and starts the server on port **27015** (`SV_LAN=1`, `de_dust2`).

To customize server name, RCON password, or AMX Mod X admins before starting:

```bash
cp .env.example .env
# Edit .env (set RCON_PASSWORD and AMXX_ADMIN_STEAMID)
docker compose up -d
```

Players on the same LAN will see the server in the CS 1.6 **LAN** server browser tab, or can connect directly via the in-game console (`~`):

```text
connect <server-lan-ip>:27015
```

Custom maps and Quake announcer WAVs download automatically from the server over LAN (`sv_allowdownload 1` + ReHLDS `sv_rehlds_force_dlmax 1`).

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
| **Metamod-R** (`1.3.0.149`) | [rehlds/Metamod-R](https://github.com/rehlds/Metamod-R) | **GPL-3.0-only** | Downloaded at build time with SHA-256 verification. |
| **AMX Mod X** (`1.9.0.5303`, base + cstrike) | [alliedmodders/amxmodx](https://github.com/alliedmodders/amxmodx) | **GPL-3.0-or-later with two special exceptions** (see details below) | Downloaded at build time with SHA-256 verification. |
| **Advanced Quake Sounds plugin** (`AQS.sma` + `AQS.ini`, v8.3) | [ClaudiuHKS/AdvancedQuakeSounds](https://github.com/ClaudiuHKS/AdvancedQuakeSounds) | **MIT** | Pawn source downloaded at build time (commit-pinned + SHA-256) and compiled via `amxxpc` into `AQS.amxx`. |
| **Quake / UT announcer WAVs** (`sound.zip`) | [ClaudiuHKS/AdvancedQuakeSounds](https://github.com/ClaudiuHKS/AdvancedQuakeSounds) | **Proprietary third-party audio** (id Software *Quake III Arena* & Epic Games *Unreal Tournament* 1999) | Never committed. Downloaded at build time (commit-pinned + SHA-256). |
| **Classic community maps** (`fy_iceworld`, `awp_map`, `cs_deagle5`, `de_rats`, `35hp_2`, `fy_pool_day`, `aim_map`) | [GameBanana](https://gamebanana.com/) (see [`manifest.json`](manifest.json)) | **Unstated original license** (GameBanana default submission tag: `CC-BY-NC-ND-4.0`) | Never committed. Downloaded at build time (URL + SHA-256). |

### Notes on Specific Licensing Findings

1. **AMX Mod X (`public/licenses/LICENSE.txt`)**: GitHub's license detector reports no single SPDX identifier for `alliedmodders/amxmodx` because its `public/licenses/LICENSE.txt` (`VERSION: AUGUST-04-2014`) is **GPL-3.0-or-later with two explicit exceptions**:
   - A **linking exception** granting permission to link AMX Mod X with the Half-Life Game Engine ("HL Engine") and Modified Game Libraries ("MODs") built with the Half-Life 1 SDK.
   - A **derivative-works dual-licensing exception** permitting Pawn/AMX Mod X plugins and modules to be licensed under GPL-2.0-or-later (plus backward compatibility for pre-August-2014 GPL-2.0-only works).
   - Third-party components noted in `public/licenses/ACKNOWLEDGEMENTS.txt` carry their own permissive licenses: Pawn Abstract Machine & Compiler (ITB CompuPhase zlib-style license), `zlib` (zlib license), and `PCRE` (BSD-3-Clause).
2. **Quake Sounds — Plugin vs. Audio**: `quake_sounds.amxx` is not part of `alliedmodders/amxmodx`. We source the actively maintained canonical AlliedModders plugin — **Advanced Quake Sounds** (`AQS.sma`, thread `#152034`) from [ClaudiuHKS/AdvancedQuakeSounds](https://github.com/ClaudiuHKS/AdvancedQuakeSounds) (MIT) — and compile it from source inside the Docker build with AMX Mod X's own `amxxpc` compiler. Although that GitHub repository has a top-level MIT `LICENSE` file covering the Pawn plugin code, the bundled announcer `.wav` files are proprietary voice clips from **id Software's *Quake III Arena*** and **Epic Games' *Unreal Tournament* (1999)**. An MIT file in a third-party repo does not re-license id Software or Epic Games audio, so the audio archive is never vendored here and is fetched only at build time from a checksummed URL.
3. **Community Maps**: Iconic 2000–2006 CS 1.6 maps (`fy_iceworld`, `awp_map`, `cs_deagle5`, `de_rats`, `35hp_2`, `fy_pool_day`, `aim_map`) were released by community mappers before standard open-source licensing was common. GameBanana attaches a default `CC-BY-NC-ND-4.0` notice to submissions, which typically reflects the platform default chosen by community re-uploaders rather than a verified grant from the original mapper. Fetching them at build time via `manifest.json` keeps the repo legally clean and avoids bloating Git history with binary `.bsp`/`.wad` files.

---

## Why ReHLDS Instead of Stock HLDS?

**Verdict: ReHLDS (`3.15.0.896`) on top of SteamCMD `-beta steam_legacy` is a strictly better base than stock HLDS for a modern CS 1.6 server.**

- **25th Anniversary HLDS compatibility issues**: Valve's November 2023 25th Anniversary HLDS update rebuilt `engine_i486.so` and `cs.so`, breaking AMX Mod X memory signatures/offsets (tracked in [alliedmodders/amxmodx#1086](https://github.com/alliedmodders/amxmodx/issues/1086)). Meanwhile, Valve's pre-anniversary `-beta steam_legacy` branch is frozen at build 8684 with unpatched engine crashes and network DoS bugs.
- **Active maintenance, security, and performance**: [rehlds/ReHLDS](https://github.com/rehlds/ReHLDS) (MIT since July 2025, actively maintained) replaces `engine_i486.so` on top of `-beta steam_legacy` with bug fixes, netchan/bzip2/dlfile exploit mitigations, SSE vector optimizations, precache inspection commands (`rescount`, `reslist`), and `sv_rehlds_force_dlmax 1` (fast in-band map and WAV transfers over LAN without needing a separate FastDL HTTP server).
- **Recommended by Metamod-R**: [rehlds/Metamod-R](https://github.com/rehlds/Metamod-R) explicitly recommends ReHLDS (`API 3.1+`).
- **Modern client compatibility**: Current Steam CS 1.6 clients (including the 25th Anniversary client, Protocol 48) connect to ReHLDS servers natively.

**Trade-offs:**
- Requires SteamCMD's `-beta steam_legacy` branch rather than the default public HLDS branch.
- Still requires SteamCMD at build time: ReHLDS only replaces the engine — Valve still supplies `cstrike/dlls/cs.so`, stock maps, models, sprites, WADs, sounds, and `steamclient.so`.
- Not binary-compatible with legacy signature-scanning modules such as Orpheu (not needed here; `AQS.sma` uses AMX Mod X 1.9's native `get_gamerules_float`).

---

## Architecture & Fail-Loudly Asset Manifest

- [`manifest.json`](manifest.json) lists every third-party download with its exact URL, SHA-256 digest, version, license, upstream page, and extraction rules.
- [`scripts/fetch_assets.py`](scripts/fetch_assets.py) downloads every asset at `docker build` time, verifies its SHA-256 digest, and validates expected archive entries. If any upstream URL returns an HTTP error (404/410/etc.), times out, or fails SHA-256 verification, **the script exits non-zero and aborts `docker build` loudly** rather than producing a half-built server.
- [`Dockerfile`](Dockerfile) builds on `ubuntu:24.04` as a non-root `steam` user, runs `tini` as PID 1 for clean `SIGTERM` handling on `docker stop`, and polls the server with a real UDP `A2S_INFO` query in [`scripts/healthcheck.sh`](scripts/healthcheck.sh).

### Included Map Rotation

Stock Valve maps and fetched community maps in [`config/mapcycle.txt`](config/mapcycle.txt):

`de_dust2` · `fy_iceworld` · `de_inferno` · `awp_map` · `de_nuke` · `cs_deagle5` · `de_rats` · `fy_pool_day` · `35hp_2` · `aim_map` · `cs_italy` · `de_aztec`

---

## Ports

| Port | Protocol | Purpose |
| :--- | :--- | :--- |
| `27015` | **UDP** | Primary CS 1.6 gameplay traffic, A2S server browser queries, and GoldSrc UDP RCON. |
| `27015` | **TCP** | TCP HLDS/RCON compatibility. |
| `26900` | **UDP** | *(Optional)* Steam/VAC communication. Commented out in `docker-compose.yml` for LAN play (`SV_LAN=1`); uncomment if hosting an internet-facing server (`SV_LAN=0`). |

---

## Adding an AMX Mod X Admin

### Option 1: Environment Variable (Recommended)

Set `AMXX_ADMIN_STEAMID` (and/or `AMXX_ADMIN_IP` for IP-based LAN admin) in `.env` or `docker-compose.yml`, then restart the container:

```env
AMXX_ADMIN_STEAMID=STEAM_0:1:12345678
# Multiple admins can be comma-separated:
# AMXX_ADMIN_STEAMID=STEAM_0:1:12345678,STEAM_0:0:87654321
# Or grant admin by LAN IP:
# AMXX_ADMIN_IP=192.168.1.50
```

**How to find your SteamID:** join the server, open the CS 1.6 console (`~`), and run `status`. Copy your `STEAM_0:...` ID next to your player name.

Once configured, open the AMX Mod X admin menu in-game by running `amxmodmenu` in console (or bind it with `bind "=" "amxmodmenu"`).

### Option 2: Direct `users.ini` Edit (No Rebuild Required)

Edit [`config/addons/amxmodx/configs/users.ini`](config/addons/amxmodx/configs/users.ini) directly and restart the container (or run `rcon amx_reloadadmins`):

```ini
"STEAM_0:1:12345678" "" "abcdefghijklmnopqrstuv" "ce"
```

---

## Customizing Without Rebuilding (`./config`)

`docker-compose.yml` bind-mounts `./config` into `/config` (read-only). On every container start, [`scripts/entrypoint.sh`](scripts/entrypoint.sh) overlays `./config/` onto `/opt/steam/hlds/cstrike/` before starting ReHLDS.

- **Edit gameplay settings**: modify [`config/server.cfg`](config/server.cfg) and run `docker compose restart` (or `rcon exec server.cfg` live).
- **Change map rotation**: modify [`config/mapcycle.txt`](config/mapcycle.txt) and [`config/addons/amxmodx/configs/maps.ini`](config/addons/amxmodx/configs/maps.ini).
- **Add or toggle AMX Mod X plugins**: drop `.amxx` files into `config/addons/amxmodx/plugins/`, add them to [`config/addons/amxmodx/configs/plugins.ini`](config/addons/amxmodx/configs/plugins.ini), and restart.
- **Customize Quake Sounds**: copy the image's default `AQS.ini` out and edit it in `./config`:
  ```bash
  docker compose cp cs16:/opt/steam/hlds/cstrike/addons/amxmodx/configs/AQS.ini \
    config/addons/amxmodx/configs/AQS.ini
  ```
  Players can also toggle Quake sounds individually in chat with `/sounds`.

---

## Environment Variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `SERVER_NAME` | `CS 1.6 LAN Server` | Server hostname shown in the server browser. |
| `MAX_PLAYERS` | `10` | Maximum player slots (sized for 4–8 LAN players with headroom). |
| `START_MAP` | `de_dust2` | Initial map loaded on startup. |
| `PORT` | `27015` | UDP/TCP listen port. |
| `SV_LAN` | `1` | `1` for LAN play, `0` for internet play. |
| `RCON_PASSWORD` | `changeme` | RCON admin password (warns on startup if left as `changeme`). |
| `RCON_PASSWORD_FILE` | *(empty)* | Optional path to a mounted secret file containing the RCON password. |
| `SV_PASSWORD` | *(empty)* | Optional password required for players to join. |
| `AMXX_ADMIN_STEAMID` | *(empty)* | Comma-separated SteamID(s) granted AMX Mod X admin (`ce` flags). |
| `AMXX_ADMIN_IP` | *(empty)* | Comma-separated LAN IP(s) granted AMX Mod X admin (`de` flags). |
| `AMXX_ADMIN_FLAGS` | `abcdefghijklmnopqrstuv` | AMX Mod X access flags for env-configured admins. |
| `EXTRA_ARGS` | *(empty)* | Additional `hlds_run` command-line arguments (e.g. `-pingboost 2`). |

---

## Verifying the Running Server

Check container health (real `A2S_INFO` UDP check):

```bash
docker compose ps
```

Verify ReHLDS, Metamod-R, AMX Mod X, Quake Sounds (`AQS.amxx`), and admins via RCON or interactive console:

```text
version          # ReHLDS 3.15.0.896-dev
meta list        # AMX Mod X — RUN
amxx plugins     # ADV. QUAKE SOUNDS (ENABLED) / AQS.amxx — running
amx_reloadadmins # Reloads and prints count of configured admins
maps *           # Lists stock + all 7 community maps
```
