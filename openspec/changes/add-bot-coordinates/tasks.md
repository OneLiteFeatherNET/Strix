# Tasks: add-bot-coordinates

**Ships as:** `feat(api)`. Proposal pull request `docs(openspec): propose add-bot-coordinates`; code pull request `feat(api): add approximate bot coordinates and the map endpoint`.

**Test runs:** unit tests run with `go test ./...` and need no database, no network and no real database file. The reader is a fake in every unit test. Tests that need PostgreSQL carry the build tag `integration` and run through Testcontainers, locally through the slot runner: `heavy go test -tags integration -p 1 ./...`. The Docker build runs through `heavy` too. Every test builds its own fixture; every time-dependent test injects the fake clock; no test sleeps and no test reads a real DB-IP file.

**Dependencies**

- Inbound from `add-stats-api`, `add-activity-stream` and `track-rate-limit-and-traffic`: the `bots`, `sessions` and `suppressed_ips` tables, the ingester, the leader loop, the cache and the error body. This change extends them and does not change their behaviour.
- Inbound from Launchpad `add-threat-globe`: it must accept `lat` and `lon` and accept `null` before any Strix release that contains this change. See group 10.
- Outbound to Kubernetes-FLUX: the path prefix `/v1/map` through the Cloudflare Tunnel Ingress, after the Strix release. See group 10.
- The code pull request contains no file under `openspec/`. Checkboxes are ticked in a follow-up pull request.

## 0. Proposal and open questions

- [ ] 0.1 (manual) Open the proposal pull request `docs(openspec): propose add-bot-coordinates` from branch `docs/propose-bot-coordinates`. It contains only `openspec/changes/add-bot-coordinates/`. Merge it before group 1 starts. Verification: `openspec validate add-bot-coordinates --strict` passes on `main`.
- [ ] 0.2 (manual) Settle open questions 1 to 6 in `design.md` with the maintainer: the DB-IP download source and SHA256 value (1; the Lanius reference Dockerfile is not in the local checkout), the default range of `/v1/map` (2), the backfill batch size (3), the `coords_built_at` column (4), the map counting rule (6). Question 5 is settled by task 8.1. Verification: the answers are written into `design.md` in the proposal pull request before the code pull request is opened.
- [ ] 0.3 (manual) Confirm that the Launchpad release that accepts `lat` and `lon` and `null` for them is planned before the Strix release, and record its version in the code pull request description. Verification: the release order of group 10 is agreed.

## 1. Rounding and lookup package (red, green)

The package `internal/geo` exposes the rounding function, the lookup over an interface and the open function for the MaxMind-format file. The unit tests use a fake reader.

- [ ] 1.1 Red: `Round1` rounds half away from zero: `60.2349` gives `60.2`, `-0.05` gives `-0.1`, `89.96` gives `90`, `-180` stays `-180`, `0` stays `0`.
- [ ] 1.2 Red: `Round1` on a value outside the WGS84 range (`91`, `-180.5`) returns an error and no value.
- [ ] 1.3 Red: a lookup of an address with an entry returns the rounded latitude and longitude and `ok` true; an address without an entry returns `ok` false and no error.
- [ ] 1.4 Red: an IPv6 address and an IPv4-mapped IPv6 address are looked up as their canonical form.
- [ ] 1.5 Red: the build time of the fake reader metadata is returned as the build time of the database, in UTC.
- [ ] 1.6 Red: opening a missing path, and a path with a file that is not a MaxMind-format database, returns an error that names the path.
- [ ] 1.7 Green: implement `Round1`, the lookup and the open function over the reader interface. Verification: tests 1.1 to 1.6 pass.

## 2. Configuration (red, green)

Configuration tests use an explicit map of environment values, not the process environment.

- [ ] 2.1 Red: `STRIX_GEOIP_CITY_PATH` defaults to `/geo/dbip-city-lite.mmdb`; an empty value disables the lookup and the config reports it disabled.
- [ ] 2.2 Red: `STRIX_GEO_BACKFILL_BATCH` defaults to `500`, accepts `1` and `5000`, and rejects `0`, `5001` and `abc`; each error names the variable.
- [ ] 2.3 Red: a set `STRIX_GEOIP_CITY_PATH` whose file cannot be opened stops the start with an error that names the variable and the path; a test uses a fake opener.
- [ ] 2.4 Green: extend the configuration loader. Verification: tests 2.1 to 2.3 pass.

## 3. Store: schema, coordinate writes, backfill and map query (red, green)

Store tests that need PostgreSQL are integration tests (tag `integration`). Each test creates its own schema and fixtures; no test depends on another's rows or order.

- [ ] 3.1 Red: migration `0005_bot_coordinates.sql` adds `lat numeric(3,1)`, `lon numeric(4,1)` and `coords_built_at timestamptz`, all nullable; a row with `lat` 90.1 or `lon` -180.1 is rejected by the check constraints; existing rows keep NULL.
- [ ] 3.2 Red: the first ingestion of an address stores `lat`, `lon` and `coords_built_at`.
- [ ] 3.3 Red: a second ingestion with the same build time keeps the stored `lat` and `lon`.
- [ ] 3.4 Red: a second ingestion with a later build time replaces `lat`, `lon` and `coords_built_at`; with an earlier build time it keeps the stored values (Q1).
- [ ] 3.5 Red: an entry-less address stores NULL `lat` and `lon` with `coords_built_at` set to the build time; a later run with the same build does not select it in the backfill.
- [ ] 3.6 Red: the backfill selection (Q2) returns bots with `coords_built_at` NULL or older than the build, never a suppressed address, in address order, at most the batch size; a second call continues after the last address.
- [ ] 3.7 Red: the backfill update (Q3) sets the values of all selected bots in one transaction; a failing row rolls back the whole batch.
- [ ] 3.8 Red: the map query (Q4) includes a bot only when its coordinates are set, it is not suppressed and it has a session with `started_at` at or after the cutoff; `bots` counts the included bots; `sessions` counts only the sessions at or after the cutoff; `lastSeen` is the latest such `started_at`.
- [ ] 3.9 Red: the map query groups by the stored `(lat, lon)` pair, returns the points sorted by `bots` descending, then `lat` ascending, then `lon` ascending, and returns at most 500 rows.
- [ ] 3.10 Red: the map query returns no row for a bot whose only sessions are older than the cutoff, even when its coordinates are set.
- [ ] 3.11 Green: migration `0005`, the upsert rule of Q1 in the write path, Q2 and Q3 for the backfill and Q4 for the map. Verification: tests 3.1 to 3.10 pass.

## 4. Ingestion hook (red, green)

Unit tests use the fake reader and the fake store from `internal/ingest`. No test uses a database or a file.

- [ ] 4.1 Red: a batch with a new bot address gets the rounded coordinates and the build time of the fake reader.
- [ ] 4.2 Red: a batch with an address that has no entry stores null coordinates and the build time.
- [ ] 4.3 Red: a batch with two events of one address performs one lookup for that address.
- [ ] 4.4 Red: with the lookup disabled, the batch stores no coordinate and makes no lookup call.
- [ ] 4.5 Green: the lookup runs in the ingestion batch builder and fills the geo data of the batch. Verification: tests 4.1 to 4.4 pass.

## 5. Backfill loop (red, green)

The backfill step runs inside the leader loop. Tests inject the fake clock and a fake leader.

- [ ] 5.1 Red: a leader tick runs the backfill once and updates at most the batch size of bots.
- [ ] 5.2 Red: a tick on an instance that does not hold the leader lock runs no backfill and updates nothing.
- [ ] 5.3 Red: an error from the store is logged without the coordinates and the next tick continues.
- [ ] 5.4 Red: a backfill run publishes no activity event (a fake broker records no call).
- [ ] 5.5 Green: the backfill step in the leader loop. Verification: tests 5.1 to 5.4 pass.

## 6. Bot views and activity feed (red, green)

- [ ] 6.1 Red: the bot list row, the bot detail, the activity item and the activity stream event carry `lat` and `lon` as JSON numbers: a fixture with `lat` 60.2 writes `60.2`, a fixture with `lat` 60.0 writes `60`.
- [ ] 6.2 Red: a bot with null coordinates writes `"lat": null` and `"lon": null` in all four responses.
- [ ] 6.3 Red: a schema test lists the exact keys of each response; the keys differ from the keys before this change only by `lat` and `lon`.
- [ ] 6.4 Red: no coordinate appears in a log line captured by a test appender during the bot-list request.
- [ ] 6.5 Green: the fields in the API views and the query columns. Verification: tests 6.1 to 6.4 pass.

## 7. Map endpoint (red, green)

Unit tests use a fake store that counts calls and records the range and the cutoff. The clock is injected.

- [ ] 7.1 Red: `GET /v1/map` without `range` passes `24h` to the store; `range=7d` and `range=30d` are passed unchanged.
- [ ] 7.2 Red: `range=1h`, `range=` and a repeated `range` answer 400 with `{"error": ...}`, `Cache-Control: no-store`, and make no store call.
- [ ] 7.3 Red: the response has exactly the keys `generatedAt`, `range` and `points`; each point has exactly `lat`, `lon`, `bots`, `sessions` and `lastSeen`; no address appears in the body.
- [ ] 7.4 Red: a successful response carries `Cache-Control: public, max-age=300`.
- [ ] 7.5 Red: the result is cached for five minutes: a repeat at 4 minutes does not call the store; a request at 5 minutes and 1 second does.
- [ ] 7.6 Red: five concurrent requests for one range while the fake store blocks cause one store call; all receive its result.
- [ ] 7.7 Red: a failed refresh serves the last good result with its original `generatedAt`; with no good result the response is 503; errors are not cached.
- [ ] 7.8 Red: the cache holds at most three entries, one per range.
- [ ] 7.9 Red: the handler writes the points of the store unchanged and in the store's order; sort and cap are enforced in the store and asserted by test 3.9, so the handler adds no sort of its own.
- [ ] 7.10 Green: the route `GET /v1/map`, the validation, the cache key and the JSON view. Verification: tests 7.1 to 7.9 pass; `go test ./...` and `gofmt -l` are clean.

## 8. Query plans and the index decision

- [ ] 8.1 Seed a PostgreSQL database with 365 days of bots and sessions at the expected size and run `EXPLAIN (ANALYZE, BUFFERS)` for Q2 (backfill selection), Q4 with each range, and the bot list. Run through `heavy`. If Q2 misses the target agreed in task 0.2, add `bots (coords_built_at)` in the same migration `0005` before the code pull request is opened, with a test that the index exists after `migrate`. Record the plans and timings in the code pull request description. Verification: the timings meet the target settled in task 0.2; the decision on the index is written in the code pull request description.

## 9. Image: geo stage (build, manual check)

- [ ] 9.1 Add a geo stage to `Dockerfile`: a pinned Alpine base; `ARG DBIP_MONTH` and `ARG DBIP_CITY_SHA256` with defaults; download `dbip-city-lite-${DBIP_MONTH}.mmdb.gz` from the base URL of open question 1; `sha256sum -c`; decompress to `/geo/dbip-city-lite.mmdb`; mode `0444`. The final stage copies it into `/geo/`. Verification: the build succeeds with the correct checksum.
- [ ] 9.2 (manual, through `heavy`) Build the image once with a wrong `DBIP_CITY_SHA256` and confirm that the build fails; build once with the correct value and confirm that the container starts as UID 65532 and reads the file. Record the image size with and without the file in the code pull request description.
- [ ] 9.3 Confirm that `STRIX_GEOIP_CITY_PATH` in the `Dockerfile` default matches the path copied by the geo stage.

## 10. Rollout order (manual, after the code pull request is merged; not part of the code pull request)

The order is mandatory. The website rejects unknown fields.

- [ ] 10.1 (manual) Release Launchpad `add-threat-globe` first. It accepts `lat` and `lon`, accepts `null` for them, and falls back to the country when they are absent. Verification: the release is live before step 10.2.
- [ ] 10.2 (manual) Release Strix through release-please. Confirm the image was built with the current `DBIP_MONTH` and `DBIP_CITY_SHA256`.
- [ ] 10.3 (manual) Kubernetes-FLUX pull request: route the path prefix `/v1/map` through the Cloudflare Tunnel Ingress, as for `/v1/groups`. Verification: `GET /v1/map?range=24h` answers 200 through the public host.
- [ ] 10.4 (manual) Deploy Strix. Watch the backfill until no bot has `coords_built_at` older than the running build (a count query by the operator, no addresses in the output). Verification: the count is zero.
- [ ] 10.5 (manual) Switch on the globe in Launchpad. Verification: the globe draws bots with coordinates and no request fails on an unknown field.
- [ ] 10.6 (manual, monthly) Bump `DBIP_MONTH` and `DBIP_CITY_SHA256`, rebuild and release. Record the step in the release routine.

## 11. Open the code pull request

- [ ] 11.1 Open the code pull request from a branch of `main` with the title `feat(api): add approximate bot coordinates and the map endpoint`. The description follows the repository's pull request template, in English. It describes the problem for the website reader: a bot is shown as an arc from where it is, and that place is only an estimate at about 11 km. It lists the response contract (`lat`, `lon`, `GET /v1/map`), the test results, the plans and timings of task 8.1, the image size of task 9.2, the release order of group 10 and the attribution of DB-IP. It contains no session attribution line. It contains no file under `openspec/`. Verification: `go`, `go-integration` and `pr-lint` are green, and `git diff --name-only origin/main` shows no path starting with `openspec/`.
