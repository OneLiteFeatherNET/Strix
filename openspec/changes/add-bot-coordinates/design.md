## Context

Strix stores one row per source address in `bots` (`ip`, `asn`, `as_org`, `country`, `first_seen`, `last_seen`, `sessions`, `max_stage`, and the traffic and rate-limit columns of later changes). The public bot views, the activity feed and the activity stream read these rows. The website needs a location per bot for a globe, and the honeypot must not publish more than an approximate place.

Facts checked in the repository on the `main` branch (2026-12-06):

- Migrations `0001` to `0004` exist. The next file is `0005_bot_coordinates.sql`.
- `internal/ingest/contract.go` names the provisional attributes `geo.country` and `geo.asn` that Lanius sends. There is no location attribute.
- `Dockerfile` builds one static binary and copies it onto `gcr.io/distroless/static-debian12:nonroot`. There is no geo stage and no data file.
- `go.mod` contains no reader for the MaxMind DB format.
- The reference Lanius `Dockerfile` named in the brief is not in the local checkout: `/mnt/projects/oss/onelitefeather/Lanius` holds only `LICENSE` and `.claude`. The only DB-IP usage found in the repositories is Blackhole's `backend-geoip-refresh` CronJob. It downloads `dbip-asn-lite-<YYYY-MM>.mmdb.gz` and `dbip-country-lite-<YYYY-MM>.mmdb.gz` from a base URL (`values.yaml`) at runtime. It does not use a City file and it has no checksum step in the build. This design therefore takes the naming pattern from Blackhole and the build-time checksum pattern from the brief, and states this as an open question (1).
- The bot-view cache is 60 seconds (`botViewTTL`), the statistics cache is five minutes (`statsTTL`), and an error body is `{"error": "<message>"}` (`writeError`).

## Decision drivers

- The website must draw every bot with a location, including the bots that were stored before this change.
- The published location must be approximate: one decimal place, no city name, no accuracy radius, no coordinate outside the bot view that carries it.
- The service must not depend on a network at runtime, and the image must be reproducible for a build month.
- Lanius must not change for this feature, so the feature can be backfilled and rolled back on the Strix side alone.
- The website rejects unknown fields. Every change to the public contract must be additive and released in the right order.

## Considered options

1. **Lanius looks up the location and sends it as attributes.** Rejected. Existing bots would need a second pass over their IP addresses, which Lanius does not have. It needs a Lanius release, a contract change and a database in every Lanius image.
2. **Strix looks up the location in a database baked into its image, at ingestion and in a backfill; it rounds and stores the value.** Chosen.
3. **Strix downloads the database at runtime with a CronJob, as Blackhole does.** Rejected. A runtime network dependency, a writable volume and a refresh job are more moving parts than a monthly rebuild. The precision of one decimal place makes the monthly freshness sufficient.
4. **Strix looks up the location per request.** Rejected. The map aggregates stored coordinates, and a per-request lookup would load the database in every request path. It would also make the bot list depend on the file.
5. **Store full precision and round only at publish time.** Rejected. Full precision would sit in the database, and the privacy rule of the maintainer is about what is stored, not only what is shown.

## Decision

Option 2.

### Lookup and build

- The Dockerfile gets a geo stage on a pinned Alpine base with `wget` and `sha256sum`. It fetches `dbip-city-lite-${DBIP_MONTH}.mmdb.gz` from the base URL, runs `sha256sum -c` against `DBIP_CITY_SHA256`, decompresses the file to `/geo/dbip-city-lite.mmdb` and sets the mode to `0444`. The final stage copies it into `/geo/`. The build fails on a checksum mismatch.
- `DBIP_MONTH` and `DBIP_CITY_SHA256` have defaults in the `Dockerfile`. The maintainer bumps both once a month and rebuilds the image. The database therefore ages up to one month between rebuilds, which is acceptable at one decimal place.
- The database build time comes from the metadata of the file (`BuildEpoch`), not from the file name. Only that value decides whether stored coordinates are older.
- `STRIX_GEOIP_CITY_PATH` defaults to `/geo/dbip-city-lite.mmdb`. Empty disables the lookup: the service then stores null coordinates and logs one warning at startup. A set path that cannot be opened or parsed is a startup error that names the variable and the path. The reader is opened once at startup and is safe for concurrent use.
- The lookup is in-process and needs no network. `internal/geo` exposes a small interface (`Lookup(addr netip.Addr) (lat, lon float64, ok bool)` plus the build time), so tests use a fake reader.

### Storage

Migration `0005_bot_coordinates.sql`:

- `ALTER TABLE bots ADD COLUMN lat numeric(3,1) NULL, ADD COLUMN lon numeric(4,1) NULL, ADD COLUMN coords_built_at timestamptz NULL`, with `CHECK (lat BETWEEN -90 AND 90)` and `CHECK (lon BETWEEN -180 AND 180)`.
- `coords_built_at` is an addition to the brief. It is needed for two rules: a stored value is replaced only by a newer database build, and a bot without an entry is not looked up again for the same build. Without it both rules would need a full database read or an endless retry of the bots without an entry. The maintainer should confirm this addition (open question 4).
- Writes are decided in SQL, in the same upsert that writes the bot row, so that the rule is the same in ingestion and in the backfill:
  - `lat`, `lon` and `coords_built_at` take the new values when `bots.coords_built_at IS NULL` or `bots.coords_built_at < EXCLUDED.coords_built_at`.
  - Otherwise the stored values stay.
- Retention and suppression need no change: a suppressed address loses its bot row, so no coordinate remains for it.

### Backfill

- The backfill is a step of the existing leader loop. It runs only while the instance holds the leader lock, like the other maintenance steps.
- One run selects at most `STRIX_GEO_BACKFILL_BATCH` bots (default 500, range 1 to 5000): `coords_built_at IS NULL OR coords_built_at < $build`, not in `suppressed_ips`, ordered by `ip`. It looks up each address in process and writes the results with one `UPDATE ... FROM unnest(...)` statement in one transaction.
- The backfill does not publish activity-stream events. A coordinate change is not an activity.
- Plan check (task 8.1) decides whether `bots (coords_built_at)` is needed.

### Public contract

Bot list rows, bot detail, the items of `GET /v1/activity` and the activity stream events gain two fields:

```json
{ "ip": "203.0.113.7", "asn": 64500, "country": "DE", "lat": 52.5, "lon": 13.4, "...": "..." }
```

- `lat` and `lon` are JSON numbers with at most one decimal place. Go marshals `60.0` as `60`, so the decimal is not forced. Latitude is in [-90, 90] and longitude in [-180, 180].
- Both are `null` together, when the database has no entry or the lookup is disabled.

`GET /v1/map?range=24h|7d|30d`:

| Parameter | Values | Default | Other values |
|---|---|---|---|
| `range` | `24h`, `7d`, `30d` | `24h` (open question 2) | 400 |

Response:

```json
{
  "generatedAt": "2026-12-06T10:00:00Z",
  "range": "24h",
  "points": [
    { "lat": 60.2, "lon": 24.9, "bots": 37, "sessions": 412, "lastSeen": "2026-12-06T09:58:10Z" }
  ]
}
```

Definition of the aggregate. Let `cutoff = generatedAt - range`. A bot is included when its coordinates are set, it is not suppressed, and at least one of its sessions has `started_at >= cutoff`. Each point covers one rounded coordinate pair:

- `bots`: the number of included bots at that coordinate.
- `sessions`: the number of sessions of those bots with `started_at >= cutoff`.
- `lastSeen`: the latest `started_at` among those sessions, RFC 3339 in UTC to the second.

The points are sorted by `bots` descending, then `lat` ascending, then `lon` ascending. At most 500 points are returned; the cut-off points are dropped and the response has no marker for it. `bots` values therefore may not sum to the number of bots of the range when the cap applies. The response has no address, username or other bot text.

Errors: a `range` that is missing (when the default applies, it is not an error), empty, unknown or repeated answers 400 with `{"error": "..."}`, with `Cache-Control: no-store`. A failed computation without a last good result answers 503, like the other list endpoints.

### Cache

- `GET /v1/map` uses the statistics cache rules: five minutes (`statsTTL`), `Cache-Control: public, max-age=300`, single-flight, stale results on refresh failure, 503 when nothing is known. The key is the validated range, so the cache holds at most three entries.
- The bot views that carry coordinates keep their 60-second cache. No cache rule changes.

### Privacy

- The stored value is rounded to 0.1 degree. The database places most addresses at the centroid of a city or a region. The coordinates are therefore an estimate of a place, not of a host, and the website must say so.
- Coordinates are never written to a log line, an error message or a metric label. The metrics of this change are counters without labels.
- The public API still shows the address in the bot views, as it does today. This change adds no new identifying data.

### Compatibility and rollout order

The Strix change adds fields and one endpoint. The website's client rejects unknown fields, so the order matters:

1. Launchpad `add-threat-globe` is released first. It must accept `lat` and `lon` and must accept `null` for them. Until a Strix release contains this change, the globe receives no coordinates and falls back to the country.
2. The Strix code pull request is merged and released through release-please. The image is built with the current `DBIP_MONTH` and `DBIP_CITY_SHA256`.
3. Kubernetes-FLUX routes `/v1/map` through the Cloudflare Tunnel Ingress. The route is a prefix path, as for `/v1/groups`.
4. Strix is deployed. The backfill runs until no bot has `coords_built_at` older than the build.
5. The website's globe is switched on.

Steps 1 and 2 are checked before step 2 is merged, not after: a release of Strix before step 1 would break the website.

### Backend queries

No PromQL or LogQL query is involved. The design depends on these SQL statements, all in `internal/store/postgres`:

- Q1: the upsert of the bot row with the coordinate rule above.
- Q2: the backfill candidate selection (`coords_built_at IS NULL OR coords_built_at < $1`, not suppressed, `ORDER BY ip LIMIT $2`).
- Q3: the backfill `UPDATE ... FROM unnest(...)`.
- Q4: the map aggregation: `bots` with coordinates, joined to `sessions` with `started_at >= $cutoff`, excluding `suppressed_ips`, grouped by `(lat, lon)`, sorted and limited.

Verified against a live backend: **no**. Q1 to Q4 are verified against PostgreSQL in the integration tests of task 3 and by plans in task 8.1; the live cluster is checked after step 4 of the rollout.

## Consequences

- The image grows by the size of the City Lite file. The exact size is measured in the code pull request and recorded in its description.
- Coordinates lag the true location of a host by up to one image build. Monthly rebuilds are a maintenance task in the release routine.
- A bot's coordinates change only when a newer database arrives; a re-check of an unchanged address does not change its row.
- A new module is in `go.mod`. It is a reader for a documented file format and has no runtime dependencies of its own.
- The public contract gains fields and one endpoint. The rollout order above is mandatory.

## Open Questions

1. **Download source and checksum.** The base URL is the one Blackhole uses (`GEOIP_BASE_URL`), and the file name follows its pattern. The SHA256 value must be taken from the published file and confirmed by the maintainer before the first build. The reference Lanius `Dockerfile` that the brief mentions does not exist in the local checkout; if the maintainer has it elsewhere, the geo stage is adjusted to it. (Maintainer, before the code pull request.)
2. **Default range of `GET /v1/map`.** This design proposes `24h` when `range` is absent. The maintainer chooses the default and whether `7d` should be the default for the globe.
3. **Backfill size and pace.** The default batch is 500 bots per leader tick. The tick interval is the existing one. At that pace, the backfill of 100 000 bots takes a few hours. The maintainer confirms the batch size.
4. **`coords_built_at`.** Added beyond the brief for the reasons above. The maintainer confirms or removes it.
5. **Index on `coords_built_at`.** Decided by the plan check of task 8.1, not in advance.
6. **Map counting rule.** The rule counts sessions in the range and bots by coordinate. The maintainer confirms that a bot that moved to another coordinate after a database build counts only at its current coordinate.
