# syntax=docker/dockerfile:1
# cs16-web: one static binary (HTML/CSS/JS embedded) on an empty base image.
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY static ./static
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /cs16-web .

FROM scratch
LABEL org.opencontainers.image.title="cs16-web"
LABEL org.opencontainers.image.description="LAN-only web front end for cs16-docker, shaped like the 2003 HLDS dialog"
LABEL org.opencontainers.image.source="https://github.com/leandrotoledo/cs16-docker"
LABEL org.opencontainers.image.licenses="MIT"
COPY --from=build /cs16-web /cs16-web
ENV CS16WEB_DATA=/data
VOLUME /data
ENTRYPOINT ["/cs16-web"]
