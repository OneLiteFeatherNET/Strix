# syntax=docker/dockerfile:1

# Strix image: one static binary (cmd/strix) on distroless, running as the nonroot user, with the DB-IP
# City Lite database (CC BY 4.0) for the approximate locations of bots.

FROM golang:1.26.11-alpine AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/strix ./cmd/strix

# Geo stage: DB-IP City Lite (CC BY 4.0) for the build month, read locally at runtime.
# DB-IP publishes no checksum list, so the file is checked for gzip integrity and its SHA-256 digest is
# written to SHA256SUMS. Pass DBIP_CITY_SHA256 to pin the digest of the downloaded .gz; the build then
# fails on any other file.
FROM debian:bookworm-slim AS geo
ARG DBIP_MONTH=
ARG DBIP_CITY_SHA256=
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /geo
RUN set -eu; \
    month="${DBIP_MONTH:-$(date -u +%Y-%m)}"; \
    curl -fsSL "https://download.db-ip.com/free/dbip-city-lite-${month}.mmdb.gz" -o city.mmdb.gz; \
    gzip -t city.mmdb.gz; \
    if [ -n "${DBIP_CITY_SHA256}" ]; then echo "${DBIP_CITY_SHA256}  city.mmdb.gz" | sha256sum -c -; fi; \
    gunzip city.mmdb.gz; \
    mv city.mmdb dbip-city-lite.mmdb; \
    chmod 0444 dbip-city-lite.mmdb; \
    sha256sum dbip-city-lite.mmdb > SHA256SUMS; \
    printf '%s\n' \
      "IP geolocation data: DB-IP City Lite (https://db-ip.com), licensed under CC BY 4.0." \
      "Month: ${month}. File: dbip-city-lite.mmdb." \
      > ATTRIBUTION.txt

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/strix /strix
COPY --from=geo /geo /geo
ENV STRIX_GEOIP_CITY_PATH=/geo/dbip-city-lite.mmdb
USER 65532:65532
ENTRYPOINT ["/strix"]
