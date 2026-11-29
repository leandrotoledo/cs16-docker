# Tasks

## 1. YaPB Asset Manifest, Container Build, & Per-Map Configs

- [x] 1.1 Add pinned `yapb` (`4.4.957`, `yapb-4.4.957-linux.tar.xz`, SHA-256 `8c095ac89b9b2ccc70a66a71d608e1a570b5268c57c6083ced8c06161533a4b1`, `The Unlicense`) to `manifest.json` extracting to `cstrike`, and verify `python3 scripts/fetch_assets.py` parses the entry cleanly (`python3 -m json.tool manifest.json >/dev/null`).
- [x] 1.2 Update `Dockerfile` to verify `cstrike/addons/yapb/bin/yapb.so` exists, register `linux addons/yapb/bin/yapb.so` in `cstrike/addons/metamod/plugins.ini`, patch `yapb.cfg` (`yb_quota "0"`, `yb_graph_auto_collect_db "0"`, and `yb_ignore_cvars_on_changelevel` preserving `yb_quota,yb_quota_mode,yb_difficulty,yb_join_after_player,yb_autovacate`), and create empty `cstrike/bots.cfg` (mirroring `cstrike/bots.cfg` in `server/dev/test.Dockerfile`); verify `Dockerfile` syntax and `grep` assertions.
- [x] 1.3 Update `config/server.cfg` (`yb_jasonmode 0`, `yb_grenadier_mode 0`, `yb_csdm_mode 0`, and `exec bots.cfg`) plus `config/addons/amxmodx/configs/maps/{35hp_2,he_glass,prefix_aim}.cfg` mode hints while leaving `prefix_surf.cfg` untouched, and verify `git diff config/addons/amxmodx/configs/maps/prefix_surf.cfg` is empty.
- [x] 1.4 Document YaPB (`The Unlicense`), custom-map navigation graph behavior (`yapb.jeefo.net` + auto-analyzer + `/data/yapb/data`), bot environment defaults, and the `surf_*` manual-disable note in `README.md`, `.env.example`, and `docker-compose.yml`, and verify `docker compose config -q` succeeds.

## 2. Go Supervisor Persistence, `bots.cfg`, & `POST /api/bots`

- [x] 2.1 Implement `syncYaPBData(cstrikeDir, dataDir)` and `writeBotsCfg(cstrikeDir, Settings)` in `server/bootstrap.go` (wired from `bootstrapContainer` / `main.go`), and add unit tests in `server/bootstrap_test.go` verifying non-destructive `/data/yapb/data` graph seeding, symlink creation, FastDL `.graph`/`addons/` rejection, and `bots.cfg` output for enabled/disabled and `fill`/`normal` modes (`cd server && go test -run 'Test.*Bots|Test.*YaPB' ./...`).
- [x] 2.2 Extend `Settings` in `server/state.go` and `envDefaults` in `server/main.go` with `BotsEnabled`, `BotQuotaMode`, `BotQuota`, `BotDifficulty`, and `BotWaitForPlayer` (including backward-compatible migration in `OpenStore` when `BotQuota == 0` and validation in `Settings.validate()`), and verify unit tests cover default seeding, legacy `state.json` upgrade, and invalid range rejection (`cd server && go test ./...`).
- [x] 2.3 Wire `writeBotsCfg` into `Controller.Start` and implement `Controller.UpdateBots` + `POST /api/bots` in `server/server.go` and `server/api.go` (persisting state, rewriting `bots.cfg`, sending live `yb_*` RCON commands, and running `yb removebots` when disabling bots), and verify API/controller unit tests and `server/README.md` documentation updates pass (`cd server && go vet ./... && go test -count=1 ./...`).

## 3. 2003 HLDS Web UI (`Start Dedicated Server` + `Bots` Tab)

- [x] 3.1 Add **Enable Bots (CPU players)** (`#f-bots`) and collapsible Bot Mode, Target players / Bot count (dynamic label), Difficulty (`Beginner`–`Expert`), and Wait-for-player controls to `#start-form` in `server/static/index.html`, `server/static/app.js`, and `server/static/valve.css`, and verify `Start Dedicated Server` hides bot fields when unchecked and submits them in `POST /api/start`.
- [x] 3.2 Add the **Bots** tab to `#running` (`Main · Configure · Bots · Statistics · Players · Bans · Console`) wired to `POST /api/bots`, plus active bot count summaries on **Main**/**Players** and a disabled **Ban** button when a `BOT` row is selected on **Players**, and verify no CSP violations or layout overflow in `.w-start` (`309px`) and `.w-running` (`620px`).
- [x] 3.3 Teach `server/dev/fakehlds/main.go` `exec bots.cfg`, `yb_*` cvars, `yb removebots`, and simulated `BOT` clients when `yb_quota > 0`, extend `server/dev/e2e.js` to cover launching with bots, toggling/tuning live on the **Bots** tab, and verifying `BOT` ban-button disabling, and verify `cd server/dev/fakehlds && go build ./...`.

## 4. End-to-End Integration Verification

- [x] 4.1 Build `server/dev/test.Dockerfile` and run `cd server && go vet ./... && go test -count=1 ./...` plus the Playwright E2E suite (`server/dev/e2e.js`) to verify Start dialog bot launch, live **Bots** tab updates, `BOT` row **Ban** guard, and state persistence across `docker restart`.

## Workflow follow-up

- Archive the change with `openspec archive add-yapb-bots` after implementation and review are complete.
