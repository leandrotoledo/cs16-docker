# syntax=docker/dockerfile:1
# TEST IMAGE ONLY. Mirrors the final stage of the real Dockerfile (same
# scripts, config, users, paths, entrypoint, healthcheck, cs16-web binary)
# but with the fakehlds test double installed as hlds_run, so the web front
# end can be exercised end to end without Steam. Never use it to play.
#
#   docker build -f web/dev/test.Dockerfile -t cs16-docker:latest .   (repo root)

FROM golang:1.24-alpine AS web
WORKDIR /src
COPY web/go.mod ./
COPY web/*.go ./
COPY web/static ./static
RUN rm -f ./*_test.go && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /cs16-web .

FROM golang:1.24-alpine AS fake
WORKDIR /src
COPY web/dev/fakehlds/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /fakehlds .

FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends rsync tini && rm -rf /var/lib/apt/lists/*
RUN groupadd -r steam && useradd -r -g steam -m -d /opt/steam -s /bin/bash steam && \
    mkdir -p /config /fastdl /data /opt/steam/hlds/cstrike/maps /opt/steam/fastdl && \
    chown -R steam:steam /config /fastdl /data /opt/steam
USER steam
WORKDIR /opt/steam/hlds
COPY --chown=steam:steam config/ /opt/steam/hlds/cstrike/
RUN rm -f cstrike/README.md && \
    for m in de_dust2 de_inferno de_nuke de_aztec cs_italy fy_iceworld fy_snow aim_map awp_map de_rats; do \
      : > cstrike/maps/$m.bsp; done && \
    printf '#!/bin/sh\n# test double standing in for Valve hlds_run\nexec /usr/local/bin/fakehlds "$@"\n' > hlds_run && chmod +x hlds_run
COPY --from=fake /fakehlds /usr/local/bin/fakehlds
COPY --chown=steam:steam scripts/entrypoint.sh ./entrypoint.sh
COPY --chown=steam:steam scripts/start-hlds.sh ./start-hlds.sh
COPY --chown=steam:steam scripts/healthcheck.sh ./healthcheck.sh
COPY --from=web /cs16-web /usr/local/bin/cs16-web
RUN chmod +x ./entrypoint.sh ./start-hlds.sh ./healthcheck.sh
VOLUME /data
EXPOSE 27015/udp 27015/tcp 8027/tcp
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s --retries=3 CMD ["./healthcheck.sh"]
ENTRYPOINT ["/usr/bin/tini", "--", "./entrypoint.sh"]
