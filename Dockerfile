# syntax=docker/dockerfile:1

# Integrated supervisor, healthcheck, and 2003 HLDS web UI (cs16-server):
# one static Go binary built first so its layer caches independently.
FROM golang:1.24-alpine AS server
WORKDIR /src
COPY server/go.mod ./
COPY server/*.go ./
COPY server/static ./static
RUN rm -f ./*_test.go && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /cs16-server .

FROM ubuntu:24.04

LABEL org.opencontainers.image.title="cs16-docker"
LABEL org.opencontainers.image.description="Counter-Strike 1.6 dedicated server (ReHLDS + Metamod-R + AMX Mod X + YaPB + Quake Sounds + classic community maps)"
LABEL org.opencontainers.image.source="https://github.com/leandrotoledo/cs16-docker"
LABEL org.opencontainers.image.licenses="MIT"

ENV DEBIAN_FRONTEND=noninteractive

# Install 32-bit runtime libraries for SteamCMD/ReHLDS/AMXX plus build/runtime utilities.
RUN dpkg --add-architecture i386 && \
    apt-get update && \
    apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        lib32gcc-s1 \
        lib32stdc++6 \
        libarchive-tools \
        libc6:i386 \
        python3 \
        tini && \
    rm -rf /var/lib/apt/lists/*

# Run HLDS as a dedicated non-root user.
RUN groupadd -r steam && \
    useradd -r -g steam -m -d /opt/steam -s /bin/bash steam && \
    mkdir -p /config /data /opt/steam/hlds /opt/steam/fastdl && \
    chown -R steam:steam /config /data /opt/steam

USER steam
WORKDIR /opt/steam

# 1. Fetch Valve's HLDS Counter-Strike 1.6 files via SteamCMD at build time.
#    Uses -beta steam_legacy (pre-25th-anniversary build <= 8684) as required by ReHLDS.
#    app_update 90 is run multiple times to work around SteamCMD's known partial-pull bug.
RUN curl -fsSL https://steamcdn-a.akamaihd.net/client/installer/steamcmd_linux.tar.gz | tar -xzf - && \
    ./steamcmd.sh \
      +@ShutdownOnFailedCommand 0 \
      +@NoPromptForPassword 1 \
      +force_install_dir /opt/steam/hlds \
      +login anonymous \
      +app_set_config 90 mod cstrike \
      +app_update 90 -beta steam_legacy validate \
      +app_update 90 -beta steam_legacy validate \
      +app_update 90 -beta steam_legacy validate \
      +quit && \
    test -f /opt/steam/hlds/cstrike/dlls/cs.so && \
    test -f /opt/steam/hlds/cstrike/maps/de_dust2.bsp && \
    test -f /opt/steam/hlds/valve/halflife.wad

# Remove SteamCMD's outdated bundled libstdc++/libgcc so the container uses Ubuntu's i386 libs.
# Link sdk32 and set steam_appid.txt (10 = Counter-Strike 1.6) to avoid Steam init warnings.
RUN rm -f /opt/steam/hlds/libstdc++.so.6 /opt/steam/hlds/libgcc_s.so.1 && \
    mkdir -p /opt/steam/.steam && \
    ln -snf /opt/steam/linux32 /opt/steam/.steam/sdk32 && \
    echo 10 > /opt/steam/hlds/steam_appid.txt

# 2. Download, SHA-256 verify, and install all third-party assets declared in manifest.json:
#    ReHLDS, Metamod-R, AMX Mod X (base + cstrike), YaPB, Advanced Quake Sounds, Quake WAVs, and custom maps.
#    Also checks BSP v30 headers, generates missing .res files, and stages FastDL (.bz2).
#    Fails loudly on any dead URL, checksum mismatch, Source VBSP map, or missing dependency.
COPY --chown=steam:steam manifest.json /opt/steam/manifest.json
COPY --chown=steam:steam scripts/fetch_assets.py /opt/steam/fetch_assets.py
RUN --mount=type=secret,id=extra_ca_bundle,target=/tmp/extra-ca.crt,mode=0444,required=false \
    SSL_CERT_FILE=$(test -s /tmp/extra-ca.crt && echo /tmp/extra-ca.crt || echo /etc/ssl/certs/ca-certificates.crt) \
    python3 /opt/steam/fetch_assets.py \
      --manifest /opt/steam/manifest.json \
      --target /opt/steam/hlds \
      --fastdl-stage /opt/steam/fastdl && \
    rm -f /opt/steam/fetch_assets.py

# 3. Compile Advanced Quake Sounds (AQS.sma) and cs16_mapmodes.sma from Pawn source with amxxpc,
#    tune AQS.ini and YaPB defaults (bots off + telemetry off until enabled), and wire Metamod-R -> AMXX + YaPB.
COPY --chown=steam:steam plugins/cs16_mapmodes.sma /opt/steam/hlds/cstrike/addons/amxmodx/scripting/cs16_mapmodes.sma
RUN cd /opt/steam/hlds/cstrike/addons/amxmodx/scripting && \
    chmod +x ./amxxpc && \
    ./amxxpc AQS.sma -o../plugins/AQS.amxx && \
    ./amxxpc cs16_mapmodes.sma -o../plugins/cs16_mapmodes.amxx && \
    test -s /opt/steam/hlds/cstrike/addons/amxmodx/plugins/AQS.amxx && \
    test -s /opt/steam/hlds/cstrike/addons/amxmodx/plugins/cs16_mapmodes.amxx && \
    test -s /opt/steam/hlds/cstrike/addons/yapb/bin/yapb.so && \
    sed -i 's/^HEADSHOT ONLY KILLER[[:space:]]*=.*/HEADSHOT ONLY KILLER =  0/' \
      /opt/steam/hlds/cstrike/addons/amxmodx/configs/AQS.ini && \
    grep -q '^HEADSHOT ONLY KILLER =  0$' /opt/steam/hlds/cstrike/addons/amxmodx/configs/AQS.ini && \
    sed -i \
      -e 's/^yb_quota .*/yb_quota "0"/' \
      -e 's/^yb_graph_auto_collect_db .*/yb_graph_auto_collect_db "0"/' \
      -e 's/^yb_ignore_cvars_on_changelevel .*/yb_ignore_cvars_on_changelevel "yb_quota,yb_quota_mode,yb_difficulty,yb_join_after_player,yb_autovacate"/' \
      /opt/steam/hlds/cstrike/addons/yapb/conf/yapb.cfg && \
    grep -q '^yb_quota "0"$' /opt/steam/hlds/cstrike/addons/yapb/conf/yapb.cfg && \
    grep -q '^yb_graph_auto_collect_db "0"$' /opt/steam/hlds/cstrike/addons/yapb/conf/yapb.cfg && \
    grep -q '^yb_ignore_cvars_on_changelevel "yb_quota,yb_quota_mode,yb_difficulty,yb_join_after_player,yb_autovacate"$' \
      /opt/steam/hlds/cstrike/addons/yapb/conf/yapb.cfg && \
    grep -q '^yb_graph_analyze_auto_start "1"$' /opt/steam/hlds/cstrike/addons/yapb/conf/yapb.cfg && \
    grep -q '^yb_graph_analyze_auto_save "1"$' /opt/steam/hlds/cstrike/addons/yapb/conf/yapb.cfg && \
    sed -i 's|^gamedll_linux "dlls/cs\.so"|gamedll_linux "addons/metamod/metamod_i386.so"|' \
      /opt/steam/hlds/cstrike/liblist.gam && \
    grep -q 'addons/metamod/metamod_i386.so' /opt/steam/hlds/cstrike/liblist.gam && \
    sed -i 's/^clientmeta no$/clientmeta yes/' \
      /opt/steam/hlds/cstrike/addons/metamod/config.ini && \
    printf 'linux addons/amxmodx/dlls/amxmodx_mm_i386.so\nlinux addons/yapb/bin/yapb.so\n' \
      > /opt/steam/hlds/cstrike/addons/metamod/plugins.ini && \
    chmod +x /opt/steam/hlds/hlds_run /opt/steam/hlds/hlds_linux

# 4. Bake default CS 1.6 LAN configs (including per-map configs) into the image.
COPY --chown=steam:steam config/ /opt/steam/hlds/cstrike/
RUN rm -f /opt/steam/hlds/cstrike/README.md && : > /opt/steam/hlds/cstrike/bots.cfg

# 5. Install the integrated supervisor, healthcheck, and 2003 HLDS web UI binary.
WORKDIR /opt/steam/hlds
COPY --from=server /cs16-server /usr/local/bin/cs16-server

# Persistent server state (last dialog settings without RCON password, ban list).
VOLUME /data

EXPOSE 27015/udp 27015/tcp 26900/udp 8080/tcp 8027/tcp

# Poll the running server with a real A2S_INFO UDP query (passes when stopped via UI).
HEALTHCHECK --interval=30s --timeout=5s --start-period=45s --retries=3 \
    CMD ["/usr/local/bin/cs16-server", "healthcheck"]

# tini handles SIGTERM cleanly and forwards it to cs16-server, which stops HLDS's process group first.
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/cs16-server"]
