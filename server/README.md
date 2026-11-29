# cs16-server

The integrated supervisor, healthcheck, and 2003 Valve HLDS-style web UI for `cs16-docker`: olive Steam chrome, Windows 9x bevels, Tahoma. It does six things: start/stop the server, change map, show the live console, send commands, kick players, manage bans.

It ships **inside the cs16-docker image** as a single static Go binary (standard library only, HTML/CSS/JS embedded) at `/usr/local/bin/cs16-server`. It performs one-time container setup on startup, serves the web UI, and supervises HLDS as a child process in the same container. There is no Docker socket, no second container, no runtime Python/Bash scripts, and no database. State is one JSON file in the `web_data` volume.

> [!WARNING]
> **LAN only. Never expose this page to the internet.** It can start and stop the game server and holds its RCON password. By default it's published on `127.0.0.1` only (no login prompt on localhost), refuses public `WEB_BIND` addresses, and requires `WEB_PASSWORD` (8+ chars) for any non-loopback `WEB_BIND` (see [Security model](#security-model)).

## Quick start

```bash
docker compose up -d
```

Open `http://127.0.0.1:8027/` and click **Start Server**. To reach it from other PCs on your LAN, set your LAN IP and a password in `.env`:

```env
WEB_BIND=192.168.1.50
WEB_PASSWORD=pick-a-long-password
```

## How it runs in the container

```text
tini ─ cs16-server (one-time setup: config sync, AMXX admins; serves web UI :8027 & FastDL :8080)
         └─ hlds_run → hlds_linux  (own process group, started/stopped from the dialog)
```

- On each **Start Server** click, `cs16-server` writes `cstrike/autoexec.cfg` (hostname, `sv_lan`, `rcon_password`, `sv_password`, `sv_downloadurl`) and `cstrike/bots.cfg` (YaPB CPU player settings, executed by `server.cfg`) and launches `hlds_run` directly.
- HLDS output still goes to the container's stdout, so `docker logs` shows the real console.
- **Stop** sends SIGTERM to HLDS's process group, then SIGKILL after 10 s. The container itself keeps running, and `/usr/local/bin/cs16-server healthcheck` reports healthy while the server is intentionally off.
- **`docker stop` / restart**: `cs16-server` shuts HLDS down cleanly first. On first boot the server waits on **Start Dedicated Server**; subsequent restarts restore whatever running/stopped state was last chosen in the dialog.
- On first boot the dialog is pre-filled from the usual `.env` variables. After that, the last values used in the dialog win.
- **RCON password**: whatever you type in the dialog. If you leave it blank, the `RCON_PASSWORD` from `.env` is used, or a random one if that's unset or still `changeme`. HLDS refuses RCON with an empty password, and this page needs RCON.
- **UDP Port** is shown but read-only. The container's port mapping fixes it, so change `PORT` in `.env` and recreate the container.

## The two screens

**Start Dedicated Server**: Server Name, Map, Network, Max. players, UDP Port, RCON Password, Secure (Valve Anti-Cheat), Enable Bots (CPU players — expanding Bot Mode, Target players / Bot count, Difficulty, and Wait for human player), Start Server. These are the original fields in the original order, minus Game, which is fixed to Counter-Strike. The map list is read from `cstrike/maps/*.bsp`, including maps you add under `./config`.

**The running window** has tabs **Main · Configure · Bots · Statistics · Players · Bans · Console**:

| Tab | What it does | Source |
| :-- | :-- | :-- |
| Main | Name, map (with **Change Map**), network, players (with bot count), address, uptime, **Stop Server** | `status`, `changelevel` |
| Configure | A short list of common cvars; select one, edit, **Apply** | `<cvar>`, `<cvar> "value"` |
| Bots | **Enable Bots (CPU players)**, fill/fixed mode, count, difficulty (`Beginner`–`Expert`), wait-for-player; **Apply** | `/data/state.json`, `bots.cfg` + live `yb_*` RCON |
| Statistics | CPU, in/out KB/s, FPS and player graph | `stats` every 5 s, only while the page is open |
| Players | Name, Auth ID, ping, loss, frags, time, address; **Kick**, **Ban** (disabled on `BOT` rows) | log feed (instant) + `status` every 10 s (ping/frags) |
| Bans | SteamID and IP bans; **Add...**, **Remove** | the JSON file, applied with `banid`/`addip` |
| Console | Live server log, plus a command line with **Send** | `logaddress_add` feed + RCON |

The close box stops the server (after a confirmation). The `_` box logs you out.

## GoldSrc specifics

### RCON is UDP challenge/response, not Source RCON

Most RCON libraries implement Source's TCP protocol, which GoldSrc doesn't speak. [`rcon.go`](rcon.go) implements the GoldSrc handshake as found in `rehlds/engine/sv_main.cpp` (`SVC_ServiceChallenge`, `SV_Rcon`, `SV_FlushRedirect`):

```text
-> FF FF FF FF  challenge rcon\n
<- FF FF FF FF  challenge rcon 1234567890\n\0
-> FF FF FF FF  rcon 1234567890 "password" status\n
<- FF FF FF FF  l<output>\0\0          (one packet per ~1400 bytes of output)
```

Replies carry no request ID, so commands are serialised. A `Bad challenge` refreshes the challenge once. A `Bad rcon_password` stops all further RCON, because ReHLDS `addip`-bans an address after repeated failures (`sv_rcon_maxfailures`). RCON goes to `127.0.0.1` inside the container.

### Live events come from `logaddress_add`, not stdout

Once RCON answers, cs16-web runs:

```text
sv_rcon_condebug 0          // ReHLDS otherwise logs every rcon packet, password included
sv_logsecret <random>
log on
logaddress_add 127.0.0.1 27099
```

HLDS then sends each log line as a UDP packet (`FF FF FF FF S<secret>L 11/29/2026 - 00:01:02: ...`, see `sv_log.cpp`). The listener is bound to loopback inside the container and accepts only packets carrying the secret. Connects, entered-the-game, disconnects, kicks, renames, team joins and map changes update the Players tab instantly, and every line appears in the Console tab.

### Bans

1. **In LAN mode every player is `STEAM_ID_LAN`.** With `sv_lan 1` (the default here), `SV_GetIDString` prints `STEAM_ID_LAN` for every Steam client, and `SV_CompareUserID` compares those printed strings. So `banid STEAM_ID_LAN` would ban everybody. **Ban** therefore uses the SteamID only when it's a real one (`STEAM_x:y:z`) and otherwise bans by IP with `addip`, telling you which it chose. Typing `STEAM_ID_LAN`, `*_ID_PENDING`, `BOT` or `HLTV` on the Bans tab is refused.
2. **Bans persist.** The JSON file in the `web_data` volume is authoritative. `banned.cfg` and `listip.cfg` are rewritten from it on every change and before every start (so `server.cfg` applies them before the first packet), and they're re-applied over RCON once the server is up. They survive map changes, server restarts, container restarts and image rebuilds.
3. Banning `127.0.0.1` (or a range containing it) is refused, because that's how the page talks to HLDS.

## Security model

| Control | Default |
| :-- | :-- |
| Publish address | Port 8027 is published on `WEB_BIND`, default `127.0.0.1`. cs16-web refuses to start if `WEB_BIND` is a public address, or `0.0.0.0` without `WEB_ALLOW_WILDCARD=1`. Allowed: loopback, RFC 1918 / ULA, link-local, CGNAT 100.64/10 (Tailscale). |
| Source address | Requests from non-LAN addresses get `403`. Docker's port publishing keeps the client's real IP, so this holds even if the port ends up exposed. |
| Login | One password (`WEB_PASSWORD` or `WEB_PASSWORD_FILE`, at least 8 characters). Failed logins are throttled. |
| Session | Random 256-bit token kept in memory, cookie `HttpOnly; SameSite=Strict`, 12 h. |
| CSRF | Every state-changing request needs an `X-CS16Web: 1` header, which cross-site forms can't send. |
| DNS rebinding | The `Host` header must be an IP literal, `localhost`, or a name in `WEB_ALLOWED_HOSTS`. |
| Headers | Strict CSP (no inline script or style), `X-Frame-Options: DENY`, `nosniff`, `no-referrer`. |
| Privilege | Runs as the image's non-root `steam` user. No Docker socket: the page can't do anything the game server's own container can't. |
| Secrets | The RCON password is never written to cs16-web's state, never sent to the browser, never shown in the Console. HLDS never sees the web password: it's stripped from HLDS's environment. |

## Configuration (`.env`)

| Variable | Default | Meaning |
| :-- | :-- | :-- |
| `WEB_PASSWORD` / `WEB_PASSWORD_FILE` | *(empty = disabled)* | Login password. Setting it enables the web front end. |
| `WEB_BIND` | `127.0.0.1` | Host address port 8027 is published on (loopback or a LAN IP). |
| `WEB_PORT` | `8027` | Host port. |
| `WEB_ALLOW_WILDCARD` | *(off)* | Set to `1` to allow `WEB_BIND=0.0.0.0`. Non-LAN clients are still rejected. |
| `WEB_ALLOWED_HOSTS` | *(empty)* | Extra host names you browse with, comma-separated (e.g. `cs.lan`). |

## Separate repo or the same image?

Same repo, same image. You preferred that, and it also makes the design simpler and safer than a sidecar. Process control becomes a child process instead of the Docker socket, so the root-equivalent socket mount, host networking and container recreation are all gone. The cost is about 8 MB of image size for the binary. The server stays fully usable without the page: with no `WEB_PASSWORD`, the startup path is the same `hlds_run` invocation as before.

## Development

```bash
go test ./...
```

The unit tests cover the RCON handshake (multi-packet replies, challenge refresh, the bad-password latch), log-packet decoding, `status`/`stats`/`maps` parsing with the engine's exact printf formats, the ban rules, the bind policy and the launch environment.

[`dev/test.Dockerfile`](dev/test.Dockerfile) builds a **test image** that mirrors the real image's final stage (same scripts, config, user, paths, healthcheck and cs16-web binary) but installs [`dev/fakehlds`](dev/fakehlds) as `hlds_run`. fakehlds is a test double, not a game server. It takes hlds_run's command line, runs `autoexec.cfg` and `server.cfg`, and reproduces the ReHLDS wire formats cs16-web uses. `fakehlds join` plays a player using a made-up handshake. [`dev/e2e.js`](dev/e2e.js) drives the real page with Playwright through autostart, stop, start from the dialog, joining, the connect line in Console, kick, ban (by IP in LAN mode), the ban holding across a server restart and a `docker restart`, unban and rejoin.

On a **scratch machine** without Steam access (this replaces the `cs16-docker:latest` tag):

```bash
docker build -f web/dev/test.Dockerfile -t cs16-docker:latest .
```

With `WEB_PASSWORD=lanparty2004` in `.env`:

```bash
docker compose up -d cs16
```

```bash
node web/dev/e2e.js
```
