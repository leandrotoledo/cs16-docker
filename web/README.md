# cs16-web

A small web front end for the cs16-docker server, built to look like Valve's 2003 HLDS dialog: olive Steam chrome, Windows 9x bevels, Tahoma. It does six things: start/stop the server, change map, show the live console, send commands, kick players, manage bans.

- **One binary, one small image.** Go standard library only. HTML/CSS/JS are embedded. The image is `FROM scratch`, about 10 MB on disk (3 MB compressed).
- **No database.** State is one JSON file (`/data/state.json`): last launch settings (never the RCON password), the ban list, the cached map list, and the container template.
- **No agent, no daemon.** It talks to the Docker Engine API over the socket, and to HLDS over UDP.

> [!WARNING]
> **LAN only. Never expose this page to the internet.** It can start and stop a container through the Docker socket, which gives root on the host, and it holds the server's RCON password. By default it refuses to bind anything except loopback or a private LAN address (see [Security model](#security-model)).

## Quick start

On the Docker host (Linux):

```bash
cp .env.example .env
```

In `.env`, set `WEB_PASSWORD` (8 or more characters) and `WEB_LISTEN` to this machine's LAN IP:

```env
WEB_PASSWORD=pick-a-long-password
WEB_LISTEN=192.168.1.50:8027
```

Create the game server container without starting it, then start the web front end:

```bash
docker compose create cs16
```

```bash
docker compose --profile web up -d web
```

Open `http://192.168.1.50:8027/`, log in, and fill in **Start Dedicated Server**. Plain `docker compose up` (no profile) works exactly as before and never starts the web front end.

## The two screens

**Start Dedicated Server**: Server Name, Map, Network, Max. players, UDP Port, RCON Password, Secure (Valve Anti-Cheat), Start Server. These are the original fields in the original order, except Game, which is fixed to Counter-Strike. They map onto the image's environment variables: `SERVER_NAME`, `START_MAP`, `SV_LAN` (LAN = 1, Internet = 0), `MAX_PLAYERS`, `PORT` (published for both UDP and TCP), `RCON_PASSWORD`, and `-insecure` in `EXTRA_ARGS` when Secure is unticked. If you leave RCON Password blank, a random one is generated, because HLDS refuses all RCON when the password is empty and this page needs RCON.

**The running window** has tabs **Main · Configure · Statistics · Players · Bans · Console**:

| Tab | What it does | Source |
| :-- | :-- | :-- |
| Main | Name, map (with **Change Map**), network, players, address, uptime, **Stop Server** | `status`, `changelevel` |
| Configure | A short list of common cvars; select one, edit, **Apply** | `<cvar>`, `<cvar> "value"` |
| Statistics | CPU, in/out KB/s, FPS and player graph | `stats` every 5 s, while someone has the page open |
| Players | Name, Auth ID, ping, loss, frags, time, address; **Kick**, **Ban** | log feed (instant) + `status` every 10 s (ping/frags) |
| Bans | SteamID and IP bans; **Add...**, **Remove** | the JSON file, applied with `banid`/`addip` |
| Console | Live server log, plus a command line with **Send** | `logaddress_add` feed + RCON |

Statistics stays in because it costs one `stats` call every 5 seconds, and only while the page is open.

The close box on the running window stops the server (after a confirmation). The `_` box logs you out.

## Separate repo or `web/`? This uses `web/`.

The request leaned toward a separate repo so the server image stays useful without the UI. That goal is met here without a second repo:

- **The server image doesn't change.** `web/` is excluded from the server's build context (root `.dockerignore`), the `Dockerfile` and `entrypoint.sh` are untouched, and the compose service sits behind `profiles: ["web"]`, so `docker compose up` behaves exactly as before.
- **The UI depends on this repo's details**: the `cs16-server` container name, the env-var contract (`RCON_PASSWORD`, `START_MAP`, `PORT`, `SV_LAN`, `EXTRA_ARGS`), `server.cfg` running `exec listip.cfg` and `exec banned.cfg`, and `log on`. Keeping both in one repo means a change to one ships with the matching change to the other.
- **`web/` is self-contained**: its own `go.mod`, `Dockerfile` and README. If it ever earns its own repo, `git subtree split -P web` moves it out with its history.

## How it works

### GoldSrc RCON (UDP challenge/response, not Source RCON)

Most RCON libraries implement Source's TCP protocol, which GoldSrc doesn't speak. [`rcon.go`](rcon.go) implements the GoldSrc handshake as found in `rehlds/engine/sv_main.cpp` (`SVC_ServiceChallenge`, `SV_Rcon`, `SV_FlushRedirect`):

```text
-> FF FF FF FF  challenge rcon\n
<- FF FF FF FF  challenge rcon 1234567890\n\0
-> FF FF FF FF  rcon 1234567890 "password" status\n
<- FF FF FF FF  l<output>\0\0          (one packet per ~1400 bytes of output)
```

Replies carry no request ID, so commands are serialised over one connected UDP socket. A `Bad challenge` refreshes the challenge once. A `Bad rcon_password` stops all further RCON until the password changes, because ReHLDS `addip`-bans an address after repeated failures (`sv_rcon_maxfailures`), and background polling would trigger that ban.

### Live events from `logaddress_add`, not stdout

Once RCON answers, cs16-web runs:

```text
sv_rcon_condebug 0          // ReHLDS otherwise logs every rcon packet, password included
sv_logsecret <random>
log on
logaddress_add <docker-bridge-gateway> 27099
```

HLDS then sends every log line as a UDP packet: `FF FF FF FF S<secret>L 11/28/2026 - 23:01:02: ...` (`sv_log.cpp`). cs16-web listens only on the Docker bridge address, never on `0.0.0.0`, and drops packets that don't come from the game container's IP or don't carry the secret. Connects, entered-the-game, disconnects, kicks, renames, team joins and map changes update the Players tab the moment they happen. Every line appears in the Console tab. The log address is re-asserted every minute, and again whenever the container restarts.

### Bans: three GoldSrc details that matter

1. **In LAN mode every player is `STEAM_ID_LAN`.** `SV_GetIDString` prints `STEAM_ID_LAN` for every Steam client when `sv_lan 1` (the default here), and `SV_CompareUserID` compares those printed strings. So `banid STEAM_ID_LAN` bans everybody. The **Ban** button therefore bans by SteamID only when the player has a real one (`STEAM_x:y:z`), and otherwise bans by IP with `addip`, telling you which it chose. Typing `STEAM_ID_LAN`, `*_ID_PENDING`, `BOT` or `HLTV` on the Bans tab is refused with an explanation.
2. **Bans survive container recreation.** `banned.cfg` and `listip.cfg` live inside the container and are lost when it's recreated. cs16-web keeps the authoritative list in its JSON file, uploads both files into the new container *before* starting it (so `server.cfg` applies them before the first packet arrives), and re-applies them over RCON once the server is up.
3. **Players on the Docker host itself all share one address.** Traffic from the host reaches the container through the bridge gateway, and so does cs16-web's own RCON traffic. Banning that address would lock the page out of the server, so it's refused with an explanation.

### Starting and stopping

Start recreates the `cs16-server` container. It inspects the existing container (normally the one `docker compose create` made) and copies its configuration (image, volumes, networks, labels, restart policy), then replaces the env vars and published port from the dialog. Removing and recreating is the only way Docker can change a published port. If no container exists yet, it uses the template saved from the last start, or failing that the bare `cs16-docker:latest` image. Stop is `docker stop` with a 10-second grace period. If the server exits on its own, the page says so and shows the exit code.

`docker compose up` and this page both manage `cs16-server`, and whichever ran last wins. That's expected: running `up` puts the `.env` settings back.

## Security model

| Control | Default |
| :-- | :-- |
| Bind address | `CS16WEB_LISTEN` must be loopback, RFC 1918 / ULA, link-local, or CGNAT (100.64/10, e.g. Tailscale). Public addresses are always refused. `0.0.0.0` is refused unless `CS16WEB_ALLOW_WILDCARD=1`. |
| Source address | Requests from non-LAN addresses get `403`, whatever the bind address. |
| Login | One password (`CS16WEB_PASSWORD` or `CS16WEB_PASSWORD_FILE`, at least 8 characters, or the binary won't start). Failed logins are throttled. |
| Session | Random 256-bit token kept in memory, cookie `HttpOnly; SameSite=Strict`, 12 h. Restarting the binary logs everyone out. |
| CSRF | Every state-changing request needs an `X-CS16Web: 1` header, which cross-site forms can't send. |
| DNS rebinding | The `Host` header must be an IP literal, `localhost`, or a name listed in `CS16WEB_ALLOWED_HOSTS`. |
| Headers | Strict CSP (`default-src 'self'`, no inline script or style), `X-Frame-Options: DENY`, `nosniff`, `no-referrer`. |
| Log feed | Bound to the Docker bridge IP only. Packets must come from the game container and carry the random `sv_logsecret`. |
| RCON password | Never written to disk by cs16-web, never sent to the browser, never shown in the Console. Read back from the container's environment after a restart. |
| Container | Compose runs it `read_only`, `cap_drop: ALL`, `no-new-privileges`. |

The Docker socket is the weak point by design: whatever can talk to it is root on the host. That's why the page is LAN-only and password-protected. If you want an extra layer, put a socket proxy such as `tecnativa/docker-socket-proxy` in front, allowing only the `containers` endpoints.

**Host networking (Linux).** The service uses `network_mode: host` so it can bind a specific LAN IP (and check that it's private), reach the game container's RCON directly, and receive its UDP log stream on the bridge. Docker Desktop on macOS and Windows is not supported.

## Configuration

| Variable | Default | Meaning |
| :-- | :-- | :-- |
| `CS16WEB_LISTEN` | `127.0.0.1:8027` | Address to serve on (see the bind rules above). Compose sets it from `WEB_LISTEN`. |
| `CS16WEB_PASSWORD` / `CS16WEB_PASSWORD_FILE` | *(required)* | Login password. Compose sets it from `WEB_PASSWORD`. |
| `CS16WEB_ALLOW_WILDCARD` | *(off)* | Set to `1` to allow `0.0.0.0` (non-LAN clients are still rejected). |
| `CS16WEB_ALLOWED_HOSTS` | *(empty)* | Extra host names you browse with, comma-separated (e.g. `cs.lan`). |
| `CS16WEB_CONTAINER` | `cs16-server` | Game server container to manage. |
| `CS16WEB_IMAGE` | `cs16-docker:latest` | Image to use when no container or saved template exists. |
| `CS16WEB_LOG_PORT` | `27099` | UDP port for the log feed, bound on the Docker bridge IP. Compose sets it from `WEB_LOG_PORT`. |
| `CS16WEB_DOCKER_SOCKET` | `/var/run/docker.sock` | Docker Engine socket. |
| `CS16WEB_DATA` | `/data` | Directory for `state.json`. |

**Known limitation:** if `cs16-server` was started outside this page with `RCON_PASSWORD_FILE` instead of `RCON_PASSWORD`, cs16-web can't read the password and says so. Start the server once from this page to fix it.

## Development

```bash
go test ./...
```

The unit tests cover the RCON handshake (including multi-packet replies, challenge refresh and the bad-password latch), log-packet decoding, `status`/`stats`/`maps` parsing with the engine's exact printf formats, the ban rules, the bind policy and the container recreation logic.

[`dev/fakehlds`](dev/fakehlds) is a **test double**, not a game server. It reproduces the ReHLDS wire formats cs16-web uses (RCON, `logaddress_add` with `sv_logsecret`, `status`, `stats`, `maps`, kick/ban/IP-filter behaviour) and reads the same environment variables as `entrypoint.sh`. `fakehlds join` plays a player using a made-up handshake. [`dev/e2e.js`](dev/e2e.js) drives the real page with Playwright: start from the dialog, join, see the connect line in Console, kick, ban (by IP in LAN mode), check that the ban holds across a stop/start that recreates the container, unban, rejoin. To run it on a machine with no Steam access:

```bash
docker build -t cs16-fakehlds:dev dev/fakehlds
```

```bash
docker tag cs16-fakehlds:dev cs16-docker:latest
```

Then follow the quick start with `WEB_LISTEN=127.0.0.1:8027` and run:

```bash
node dev/e2e.js
```

Only do the `docker tag` step on a scratch machine: it replaces the real server image tag.
