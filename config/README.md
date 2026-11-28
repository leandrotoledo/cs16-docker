# Server Configuration Bind Mount (`./config`)

This directory is bind-mounted into `/config` inside the container and overlaid
onto `/opt/steam/hlds/cstrike/` on every startup. You can edit any file here and
restart the container (`docker compose restart`) without rebuilding the image.

## Included Files

- `server.cfg` — Gameplay, rate, voice, and ReHLDS cvars for 4–8 player LAN games.
- `mapcycle.txt` — Automatic map rotation (classic Valve + community maps).
- `motd.txt` — Message of the Day shown when players join.
- `addons/amxmodx/configs/plugins.ini` — Enabled AMX Mod X plugins (including `AQS.amxx`).
- `addons/amxmodx/configs/modules.ini` — Enabled AMX Mod X modules (`sqlite` enabled for AQS).
- `addons/amxmodx/configs/maps.ini` — Maps shown in the AMX Mod X `amx_mapmenu` / vote menu.
- `addons/amxmodx/configs/users.ini` — Static AMX Mod X admin accounts (merged with `AMXX_ADMIN_STEAMID` / `AMXX_ADMIN_IP` env vars at startup).

## Adding Custom Plugins or Overriding Quake Sounds Config

- **Add a third-party AMX Mod X plugin**: drop `my_plugin.amxx` into
  `config/addons/amxmodx/plugins/my_plugin.amxx`, add `my_plugin.amxx` to
  `config/addons/amxmodx/configs/plugins.ini`, and restart the container.
- **Customize Quake Sounds (`AQS.ini`)**: copy the image's default config out
  (`docker compose cp cs16:/opt/steam/hlds/cstrike/addons/amxmodx/configs/AQS.ini config/addons/amxmodx/configs/AQS.ini`),
  edit it, and restart the container.
