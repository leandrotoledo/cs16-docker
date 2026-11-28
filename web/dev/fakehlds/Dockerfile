# Test double only: builds a stand-in for cs16-docker:latest so cs16-web can
# be exercised without Steam. Never use this as a game server.
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /fakehlds .

FROM alpine:3.20
RUN adduser -D -h /opt/steam steam && mkdir -p /opt/steam/hlds/cstrike && chown -R steam /opt/steam
COPY --from=build /fakehlds /usr/local/bin/fakehlds
USER steam
WORKDIR /opt/steam/hlds
ENTRYPOINT ["/usr/local/bin/fakehlds"]
