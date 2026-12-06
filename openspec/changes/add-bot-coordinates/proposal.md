## Why

The website is going to show the honeypot's bots on a 3D globe: one arc from each bot's approximate location to the honeypot in Helsinki. Strix stores per bot an address, an ASN and a country, but no location below the country level, and Lanius does not send one. Without coordinates the globe has nothing to draw.

BLUF: Strix looks up an approximate location for every bot address in a DB-IP City Lite database that is baked into the Strix image at build time. It rounds the latitude and longitude to one decimal place (about 11 km), stores them on the bot, and publishes them as `lat` and `lon` in the bot views and the activity feed. A new `GET /v1/map` returns aggregated points for the globe without any address. Strix makes no network request to look up a location, publishes no city, region or accuracy radius, and backfills the bots that already exist.

**Commit type and scope:** `feat(api)`. The code pull request is titled `feat(api): add approximate bot coordinates and the map endpoint`.

**Current state (checked on `main`, 2026-12-06):**

- `bots` holds `asn`, `as_org` and `country`. There are no coordinates.
- Lanius sends `geo.country` and `geo.asn` (provisional names in `internal/ingest/contract.go`). It sends no location.
- The Strix image is a distroless static image with one binary. It contains no geo database.
- No DB-IP data is downloaded anywhere in Strix. Blackhole refreshes DB-IP ASN and country files at runtime; this change follows the naming pattern but not the runtime download.

## What Changes

- **Lookup in Strix, not in Lanius.** Strix reads `dbip-city-lite-<YYYY-MM>.mmdb` from a local path (`STRIX_GEOIP_CITY_PATH`, default `/geo/dbip-city-lite.mmdb`). The lookup runs in-process for each new bot address and for existing bots in a backfill. Lanius does not change.
- **Build-time download with a checksum.** The Dockerfile gets a geo stage. It downloads the DB-IP City Lite file for the build month (build argument `DBIP_MONTH`), checks its SHA256 against a build argument (`DBIP_CITY_SHA256`), and fails the build on a mismatch. The file is copied into the image and is readable by the nonroot user.
- **Precision and fields.** Latitude and longitude are rounded half away from zero to one decimal place and stored as `numeric`. The stored record also has the build time of the database that produced the value. Nothing else from the database is stored or published.
- **Storage.** Migration `0005_bot_coordinates.sql` adds nullable `lat`, `lon` and `coords_built_at` to `bots`. Coordinates are set on first sight and replaced when the address is seen again with a newer database build. A bot without a database entry gets null coordinates and the build time, so it is not looked up again until the next build.
- **Backfill.** Under the existing leader lock, Strix fills bots whose coordinates are unset or older than the running database build, in batches of at most `STRIX_GEO_BACKFILL_BATCH` (default 500), ordered by address. Suppressed addresses are never selected.
- **Public fields (additive, all nullable):**
  - `lat` and `lon` (JSON numbers, degrees, WGS84, at most one decimal place, or `null`) in the bot list rows, the bot detail, the items of `GET /v1/activity` and the events of the activity stream.
- **New `GET /v1/map?range=24h|7d|30d`.** It returns `{generatedAt, range, points}` where each point is `{lat, lon, bots, sessions, lastSeen}`. Points are grouped by the rounded coordinate, sorted by `bots` descending, and capped at 500. The response carries no address. It is cached for five minutes like `GET /v1/stats`. Errors use the `{error}` body of the other endpoints.
- **Attribution.** The data is DB-IP Lite, licensed CC BY 4.0. The website already credits DB-IP. That credit covers this data and must stay in place while the globe shows it.

## Impact

- Affected capabilities: new `bot-coordinates`. ADDED requirements in `honeypot-stats-api` (the map endpoint and the coordinate fields) and in `stats-caching` (map caching). No existing requirement text changes, so this change does not depend on the archive state of `add-stats-api`.
- Affected code (code pull request only): new package `internal/geo`, `internal/config` (two variables), `internal/store/migrate` (migration 0005), `internal/store/postgres` (write, backfill and map queries), `internal/ingest` (lookup hook), `internal/api` (fields and the handler), `cmd/strix` (wiring), `Dockerfile` (geo stage).
- One new Go module: a reader for the MaxMind DB format, which is the format of the DB-IP file. Writing a parser by hand is not justified. The exact module and version are chosen in the code pull request and checked against the module proxy then.
- Outbound to Kubernetes-FLUX: the path prefix `/v1/map` must be routed through the Cloudflare Tunnel Ingress. It is a separate Flux pull request after the Strix release.
- Inbound to Launchpad: `add-threat-globe` reads `lat` and `lon` and draws the arcs. It must be released before any Strix release that contains this change, because the website rejects unknown fields. See the rollout order in `design.md`.
- No change to ingestion of events, retention, Loki, Mimir, `GET /v1/stats`, groups, the rate-limit or the traffic fields.

## Out of Scope

- City names, regions, postal codes, ISP or organisation details beyond what the bot views already show, and accuracy radii. None of them is stored from the database or published.
- Coordinates with more than one decimal place, and any other source of coordinates (for example from Lanius or from a second database).
- Any authentication or API key. All endpoints stay public.
- The globe itself, its arcs and the honeypot's own position. Those are in Launchpad (`add-threat-globe`).
- Coordinates as metric labels in Mimir or as Loki labels. Coordinates never become a metric label.
- Runtime downloads of the database, live database updates and a refresh job. The database changes only with a rebuild of the image.
- Any change to `GET /v1/groups`, `GET /v1/stats` or the Mimir series.
- A per-session location. Sessions carry no coordinates; only bots do.
