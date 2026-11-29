# Server Configuration Bind Mount (`./config`)

This directory is bind-mounted into `/config` inside the container and overlaid
onto `/opt/steam/hlds/cstrike/` on every startup. You can edit any file here and
restart the container (`docker compose restart`) without rebuilding the image.

## Included Files

- `server.cfg` — Default 4–8 player LAN gameplay, physics, rate, voice, and teardown resets (re-executed on every map change via `mapchangecfgfile "server.cfg"`).
- `mapcycle.txt` — Automatic default map rotation (all 9 Tier 1 community maps + classic Valve anchors).
- `motd.txt` — Message of the Day shown when players join.
- `addons/amxmodx/configs/plugins.ini` — Enabled AMX Mod X plugins (`cs16_mapmodes.amxx`, `AQS.amxx`, and core admin/map plugins).
- `addons/amxmodx/configs/modules.ini` — Enabled AMX Mod X modules (`sqlite` enabled for AQS; `fun`, `cstrike`, `hamsandwich` auto-loaded).
- `addons/amxmodx/configs/maps.ini` — Tier 1, Tier 2, and classic Valve maps shown in `amx_mapmenu` / vote menu.
- `addons/amxmodx/configs/users.ini` — Static AMX Mod X admin accounts (merged with `AMXX_ADMIN_STEAMID` / `AMXX_ADMIN_IP` env vars at startup).
- `addons/amxmodx/configs/maps/` — Per-map and prefix-based overrides (`prefix_fy.cfg`, `prefix_aim.cfg`, `prefix_surf.cfg`, `scoutzknivez.cfg`, `awp_map.cfg`, `cs_deagle5.cfg`, `he_glass.cfg`, `35hp_2.cfg`, `aim_texture.cfg`).

## Adding Custom Maps, Plugins, or Overriding Quake Sounds

- **Add a per-map config**: create `config/addons/amxmodx/configs/maps/<mapname>.cfg` (or `prefix_<prefix>.cfg`) and restart. Defaults are automatically restored by `server.cfg` when the next map loads.
- **Add a custom map at runtime**: drop `.bsp` (and any `.wad`/`.res`/`.wav`/`.tga` dependencies) into `./config/` matching the `cstrike/` layout — `cs16-server` serves them immediately over built-in FastDL and syncs them into `cstrike/` on restart.
- **Add a third-party AMX Mod X plugin**: drop `my_plugin.amxx` into
  `config/addons/amxmodx/plugins/my_plugin.amxx`, add `my_plugin.amxx` to
  `config/addons/amxmodx/configs/plugins.ini`, and restart.
- **Customize Quake Sounds (`AQS.ini`)**: copy the image's default config out
  (`docker compose cp cs16:/opt/steam/hlds/cstrike/addons/amxmodx/configs/AQS.ini config/addons/amxmodx/configs/AQS.ini`),
  edit it, and restart.
