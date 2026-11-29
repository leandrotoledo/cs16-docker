# syntax=docker/dockerfile:1
# TEST IMAGE ONLY. Mirrors the final stage of the real Dockerfile (same
# config, users, paths, cs16-server binary, healthcheck) but with the fakehlds
# test double installed as hlds_run so the UI can be exercised end to end
# without Steam. Never use it to play.
#
#   docker build -f server/dev/test.Dockerfile -t cs16-docker:test .   (repo root)

FROM golang:1.24-alpine AS server
WORKDIR /src
COPY server/go.mod ./
COPY server/*.go ./
COPY server/static ./static
RUN rm -f ./*_test.go && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /cs16-server .

FROM golang:1.24-alpine AS fake
WORKDIR /src
COPY server/dev/fakehlds/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /fakehlds .

FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends tini && rm -rf /var/lib/apt/lists/*
RUN groupadd -r steam && useradd -r -g steam -m -d /opt/steam -s /bin/bash steam && \
    mkdir -p /config /data /opt/steam/hlds/cstrike/maps /opt/steam/fastdl && \
    chown -R steam:steam /config /data /opt/steam
USER steam
WORKDIR /opt/steam/hlds
COPY --chown=steam:steam config/ /opt/steam/hlds/cstrike/
RUN rm -f cstrike/README.md && : > cstrike/bots.cfg && \
    mkdir -p cstrike/addons/yapb/data/graph && printf 'GRAPH' > cstrike/addons/yapb/data/graph/de_dust2.graph && \
    for m in de_dust2 de_inferno de_nuke de_aztec cs_italy fy_iceworld fy_snow aim_map awp_map de_rats; do \
      : > cstrike/maps/$m.bsp; done && \
    printf '#!/bin/sh\n# test double standing in for Valve hlds_run\nexec /usr/local/bin/fakehlds "$@"\n' > hlds_run && chmod +x hlds_run
COPY --from=fake /fakehlds /usr/local/bin/fakehlds
COPY --from=server /cs16-server /usr/local/bin/cs16-server
VOLUME /data
EXPOSE 27015/udp 27015/tcp 8080/tcp 8027/tcp
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s --retries=3 CMD ["/usr/local/bin/cs16-server", "healthcheck"]
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/cs16-server"]
