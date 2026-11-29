# syntax=docker/dockerfile:1

# Optional web front end (cs16-web): one static Go binary, enabled at runtime
# by setting WEB_PASSWORD. Built first so its layer caches independently.
FROM golang:1.24-alpine AS web
WORKDIR /src
COPY web/go.mod ./
COPY web/*.go ./
COPY web/static ./static
RUN rm -f ./*_test.go && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /cs16-web .

FROM ubuntu:24.04

LABEL org.opencontainers.image.title="cs16-docker"
LABEL org.opencontainers.image.description="Counter-Strike 1.6 dedicated server (ReHLDS + Metamod-R + AMX Mod X + Quake Sounds + classic community maps)"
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
        rsync \
        tini && \
    rm -rf /var/lib/apt/lists/*

# Run HLDS as a dedicated non-root user.
RUN groupadd -r steam && \
    useradd -r -g steam -m -d /opt/steam -s /bin/bash steam && \
    mkdir -p /config /fastdl /data /opt/steam/hlds /opt/steam/fastdl && \
    chown -R steam:steam /config /fastdl /data /opt/steam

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
#    ReHLDS, Metamod-R, AMX Mod X (base + cstrike), Advanced Quake Sounds, Quake WAVs, and custom maps.
#    Then audit every map's BSP v30 binary + WAD3/sky/sound/model dependencies and stage FastDL (.bz2).
#    Fails loudly on any dead URL, checksum mismatch, Source VBSP map, or missing texture/dependency.
COPY --chown=steam:steam manifest.json /opt/steam/manifest.json
COPY --chown=steam:steam scripts/fetch_assets.py /opt/steam/fetch_assets.py
COPY --chown=steam:steam scripts/verify_maps.py /opt/steam/verify_maps.py
RUN --mount=type=secret,id=extra_ca_bundle,target=/tmp/extra-ca.crt,mode=0444,required=false \
    SSL_CERT_FILE=$(test -s /tmp/extra-ca.crt && echo /tmp/extra-ca.crt || echo /etc/ssl/certs/ca-certificates.crt) \
    python3 /opt/steam/fetch_assets.py \
      --manifest /opt/steam/manifest.json \
      --target /opt/steam/hlds && \
    python3 /opt/steam/verify_maps.py \
      --manifest /opt/steam/manifest.json \
      --target /opt/steam/hlds \
      --fastdl-stage /opt/steam/fastdl && \
    rm -f /opt/steam/fetch_assets.py /opt/steam/verify_maps.py

# 3. Compile Advanced Quake Sounds (AQS.sma) and cs16_mapmodes.sma from Pawn source with amxxpc,
#    tune AQS.ini so everyone on the LAN hears headshot announcements, and wire Metamod-R -> AMXX.
COPY --chown=steam:steam plugins/cs16_mapmodes.sma /opt/steam/hlds/cstrike/addons/amxmodx/scripting/cs16_mapmodes.sma
RUN cd /opt/steam/hlds/cstrike/addons/amxmodx/scripting && \
    chmod +x ./amxxpc && \
    ./amxxpc AQS.sma -o../plugins/AQS.amxx && \
    ./amxxpc cs16_mapmodes.sma -o../plugins/cs16_mapmodes.amxx && \
    test -s /opt/steam/hlds/cstrike/addons/amxmodx/plugins/AQS.amxx && \
    test -s /opt/steam/hlds/cstrike/addons/amxmodx/plugins/cs16_mapmodes.amxx && \
    sed -i 's/^HEADSHOT ONLY KILLER[[:space:]]*=.*/HEADSHOT ONLY KILLER =  0/' \
      /opt/steam/hlds/cstrike/addons/amxmodx/configs/AQS.ini && \
    grep -q '^HEADSHOT ONLY KILLER =  0$' /opt/steam/hlds/cstrike/addons/amxmodx/configs/AQS.ini && \
    sed -i 's|^gamedll_linux "dlls/cs\.so"|gamedll_linux "addons/metamod/metamod_i386.so"|' \
      /opt/steam/hlds/cstrike/liblist.gam && \
    grep -q 'addons/metamod/metamod_i386.so' /opt/steam/hlds/cstrike/liblist.gam && \
    sed -i 's/^clientmeta no$/clientmeta yes/' \
      /opt/steam/hlds/cstrike/addons/metamod/config.ini && \
    printf 'linux addons/amxmodx/dlls/amxmodx_mm_i386.so\n' \
      > /opt/steam/hlds/cstrike/addons/metamod/plugins.ini && \
    chmod +x /opt/steam/hlds/hlds_run /opt/steam/hlds/hlds_linux

# 4. Bake default CS 1.6 LAN configs (including per-map configs) into the image.
COPY --chown=steam:steam config/ /opt/steam/hlds/cstrike/
RUN rm -f /opt/steam/hlds/cstrike/README.md

# 5. Install entrypoint, launcher and healthcheck scripts, plus the optional
#    web front end (inactive unless WEB_PASSWORD is set).
WORKDIR /opt/steam/hlds
COPY --chown=steam:steam scripts/entrypoint.sh ./entrypoint.sh
COPY --chown=steam:steam scripts/start-hlds.sh ./start-hlds.sh
COPY --chown=steam:steam scripts/healthcheck.sh ./healthcheck.sh
COPY --from=web /cs16-web /usr/local/bin/cs16-web
RUN chmod +x ./entrypoint.sh ./start-hlds.sh ./healthcheck.sh

# Web front end state (settings without the RCON password, ban list).
VOLUME /data

EXPOSE 27015/udp 27015/tcp 26900/udp 8027/tcp

# Poll the running server with a real A2S_INFO UDP query.
HEALTHCHECK --interval=30s --timeout=5s --start-period=45s --retries=3 \
    CMD ["./healthcheck.sh"]

# tini handles SIGTERM from `docker stop` cleanly since hlds_run ignores PID 1 signals.
# In web mode tini's child is cs16-web, which stops HLDS's process group first.
ENTRYPOINT ["/usr/bin/tini", "--", "./entrypoint.sh"]
