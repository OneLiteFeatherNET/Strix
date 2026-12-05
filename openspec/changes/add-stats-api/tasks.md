# Tasks: add-stats-api

**Ships as:** `feat(api)`. Proposal pull request `docs(openspec): propose add-stats-api`; code pull request `feat(api): serve honeypot statistics and bot profiles`.

**Test runs:** unit tests run with `go test ./...` and need no database. Integration tests carry the build tag `integration`, start PostgreSQL through Testcontainers, and run locally through the slot runner: `heavy go test -tags integration -p 1 ./...`.

**Dependencies**

- Inbound from `add-honeypot-server` (Lanius): the metric names, the log record shape and the session identifier in its design are the contract. Every event record carries `lanius.session_id`, and a `disconnect` record carries `lanius.duration_ms`. Strix's queries and ingestion are written against them.
- Inbound from Kubernetes-FLUX `add-minecraft-honeypot`, task 1.3 (synthetic OTLP check): before the Loki selector and the JSON field names of group 7 are merged, the Loki line shape and the stream labels must be confirmed on the live cluster. If they differ from `design.md`, update the constants and their golden tests in this change before the code pull request is opened.
- Inbound from Kubernetes-FLUX `add-minecraft-honeypot`: the CloudNativePG cluster and the `STRIX_DATABASE_URL` secret must exist before the live checks of groups 5 to 10.
- Outbound to Kubernetes-FLUX: the release 0.1.0 and the published image (`harbor.onelitefeather.dev/onelitefeather/strix`) are prerequisites for the Flux code pull request. The release is done in Kubernetes-FLUX group 2 after this code pull request is merged. The public route covers `/v1/stats`, `/v1/bots` and `/v1/activity`.
- Outbound to Launchpad (`add-threat-landscape-page`): the response contracts in `design.md` are what the website reads.
- The code pull request contains no file under `openspec/`. Checkboxes are ticked in a follow-up pull request.

## 0. Proposal and repository setup

- [ ] 0.1 (manual) Open the pull request `chore(openspec): initialise openspec` from branch `chore/openspec-init`. It contains `openspec/config.yaml`, `openspec/specs/.gitkeep`, `openspec/changes/archive/.gitkeep` and `.gitignore`. Merge it. Verification: `openspec/config.yaml` on `main` declares `schema: spec-driven`.
- [ ] 0.2 (manual) Open the proposal pull request `docs(openspec): propose add-stats-api` from branch `docs/openspec-propose`. It contains only `openspec/changes/add-stats-api/`. Merge it before group 2 starts. Verification: `openspec validate add-stats-api --strict` passes on `main`.
- [ ] 0.3 Open the bootstrap pull request `ci(release): bootstrap go ci, release-please and renovate`. It adds `go.mod` (module `github.com/OneLiteFeatherNET/strix`, Go 1.26 as in grus), `.github/workflows/go.yml` (copied from grus: gofmt, vet, test, build), `.github/workflows/pr-lint.yml`, `.github/workflows/release-please.yml`, `release-please-config.json` (release-type `simple`, changelog sections as in grus), `.release-please-manifest.json` with `"." : "0.0.0"`, `commitlint.config.mjs` and `renovate.json`. Verification: the `go` and `pr-lint` checks pass.
- [ ] 0.4 (manual) Repository settings: branch protection on `main` requiring the `go`, `go-integration` and `pr-lint` checks, and the Harbor push secrets used by the other repositories. Verification: a test pull request without the checks cannot merge.

## 1. Configuration (red, green)

- [ ] 1.1 Red: table-driven test of the configuration read from an injected lookup function (not the process environment): `STRIX_LISTEN` defaults to `:8080`; `STRIX_JOB` defaults to `lanius`; `STRIX_MIMIR_URL`, `STRIX_LOKI_URL` and `STRIX_DATABASE_URL` are required; a URL without scheme or host is rejected; `STRIX_INGEST_INTERVAL` defaults to `30s` and rejects values below `5s`; `STRIX_ALLOWED_ORIGINS` is split on commas and trimmed; an origin with a path is rejected. Each error names the variable. The error for `STRIX_DATABASE_URL` contains neither the value nor any part of it.
- [ ] 1.2 Green: the `config` package.

## 2. Clock, cache and singleflight (red, green)

All tests inject a fake clock and use channels to control the fake backend. No test sleeps.

- [ ] 2.1 Red: a fresh statistics entry is served without a backend call; an entry older than five minutes (clock advanced in the test) triggers exactly one fetch.
- [ ] 2.2 Red: concurrent requests for the same key while a fetch is in flight produce exactly one backend fetch and all receive its result (the fake backend blocks on a channel that the test releases).
- [ ] 2.3 Red: a failed fetch serves the last good value with its original `generatedAt`; with no last good value it reports an error.
- [ ] 2.4 Red: after a failed fetch, no new fetch starts within 30 seconds of the clock; after 30 seconds it starts again.
- [ ] 2.5 Red: entries for `24h`, `7d` and `30d` are independent.
- [ ] 2.6 Green: the cache with an injected clock, a singleflight collapse built on `sync.Mutex` and a channel (standard library only), and the failure backoff.
- [ ] 2.7 Red: bot-view entries (list, detail, activity) live 60 seconds; a result for a 400 or 404 is never stored; a failed computation is not stored.
- [ ] 2.8 Red: the bot-view cache holds at most 256 keys; a 257th key evicts the least recently used one, and the evicted key is computed again on its next request.
- [ ] 2.9 Green: per-key TTL, the bounded least-recently-used store and the no-cache rule for errors.

## 3. Mimir and Loki clients (red, green)

- [ ] 3.1 Red: the Prometheus client sends `GET {base}/api/v1/query` (instant) and `GET {base}/api/v1/query_range` (range) with the query text unchanged, and decodes `vector`, `matrix` and empty results. Tested against an `httptest.Server`.
- [ ] 3.2 Red: the Prometheus client maps an HTTP 500, a response with `"status":"error"`, and invalid JSON to typed errors, and a cancelled context to a cancellation error.
- [ ] 3.3 Green: the Prometheus client, standard library only, with a request context per figure.
- [ ] 3.4 Red: the Loki client sends `GET {base}/loki/api/v1/query_range` with `query`, `start`, `end`, `direction=forward` and `limit`, and decodes the streams with their timestamped lines (nanosecond timestamps as strings). It maps errors as in 3.2.
- [ ] 3.5 Green: the Loki client.

## 4. Query builder and response assembly (red, green)

- [ ] 4.1 Red: golden tests of every PromQL string for the three ranges (`24h`, `7d`, `30d`), with the job name from configuration. The golden strings are those in `design.md`, decision 2.
- [ ] 4.2 Green: the query builder as pure functions.
- [ ] 4.3 Red: the response mapper, fed with fixture results, produces integers rounded from floats, top lists of at most 10 entries sorted by count descending with ties by key ascending, `topCountries` without `unknown`, `series.step` of `1h`, `6h` and `1d` for the three ranges, and `totals.uniqueSources` taken from the store's count for all three ranges. It sets `uniqueSources` to `null` when the store call fails while the other figures succeed.
- [ ] 4.4 Green: the mapper.
- [ ] 4.5 Red: a schema test serialises a statistics response and compares the set of JSON keys with the contract's keys exactly, so that no field outside the contract (no IP address, username, text or ASN) can appear.
- [ ] 4.6 Green: the response types with explicit JSON tags.
- [ ] 4.7 Verification in the live check (not a unit test): the Loki selector and field names of group 7 match the synthetic check, and the PromQL of 4.1 matches the Mimir series of the honeypot. Record the result in the code pull request.

## 5. Database schema and migrations (red, green)

- [ ] 5.1 Red (integration): the migration runner applies the embedded migrations to an empty PostgreSQL; a second run changes nothing; two runners started at the same time apply each migration exactly once (advisory transaction lock); a database holding a version the binary does not know is refused.
- [ ] 5.2 Green: `internal/store/migrate` with `embed`, the `schema_migrations` table and the advisory transaction lock; migration `0001_init.sql` with the tables, indexes and `ingest_cursor` and `suppressed_ips` of `design.md`, section "Database". `sessions` has `duration_ms`.
- [ ] 5.3 Red (integration): every index listed in `design.md` exists after migration (checked through `pg_indexes`), and the unique constraint on `events.dedup_key` rejects a second row with the same key.
- [ ] 5.4 Green: any missing index or constraint from 5.3.

## 6. Repository layer (red, green)

- [ ] 6.1 Red: a `Store` interface in `internal/store` with the operations the rest of the service needs: write a batch (sessions, events, derived bot rows and the cursor in one transaction), read and write the cursor, the bot list with filters and keyset cursor, the bot detail with recent sessions and their events, the activity feed, the unique-source count for a range, the retention delete, and the leader lock. A shared contract test suite is parameterised over the implementations.
- [ ] 6.2 Green: an in-memory implementation in `internal/store/storetest`, used by unit tests, and the PostgreSQL implementation with `pgx/v5` and `pgxpool`, used by integration tests and the service.
- [ ] 6.3 Red (integration): keyset pagination of the bot list returns each bot exactly once across pages when several bots share the same `lastSeen` (ties broken by address).
- [ ] 6.4 Green: the keyset queries and the tie-breaker.
- [ ] 6.5 Red: the `Suppress` operation (one transaction) stores the address in `suppressed_ips` once, deletes its events, sessions and bot row, and leaves other bots untouched; a second call changes nothing. The bot list, bot detail and activity feed exclude suppressed addresses (anti-join on `suppressed_ips`); the contract suite runs these cases against both implementations.
- [ ] 6.6 Green: the suppression operation and the anti-join in the queries.

## 7. Bot ingestion (red, green)

Unit tests use the in-memory store, an `httptest.Server` as the fake Loki, and an injected clock. Integration tests use PostgreSQL.

- [ ] 7.1 Red: a Loki line maps to an event: the event name from `lanius.event`, the address from `client.address` parsed with `net/netip`, the session identifier, and the timestamp from the entry's nanosecond value. Text is cut to 256 characters with NUL bytes removed. Text of `login`, `l`, `register` and `reg` commands is dropped. A line with an unknown event name or an invalid address is skipped and counted by reason, and its content is not logged.
- [ ] 7.2 Red: the dedup key is equal for identical lines and differs when the timestamp, session identifier, event name or any attribute changes; two identical lines in one batch are stored once.
- [ ] 7.3 Red: the stage mapping: a status handshake gives `ping`; a login handshake or a login-type command gives `login`; chat or a command gives `chat_or_command`; a payload gives `payload`; a session's stage never decreases; `ended_at` is set from a `disconnect` line.
- [ ] 7.4 Red: a batch is committed together with the cursor; a failing store leaves the cursor unchanged, and the next cycle reads the same lines again.
- [ ] 7.5 Red: the cursor moves to the newest timestamp read minus 60 seconds; lines read again are dropped by the dedup key.
- [ ] 7.6 Red: a Loki error (HTTP 500 or refused connection from the fake server) keeps the cursor; the next attempt waits longer, up to five minutes, measured with the injected clock. No test sleeps.
- [ ] 7.7 Red: at most 5000 lines per request and 20 requests per cycle; when the cap is reached and lines remain, the next cycle starts without waiting for the interval.
- [ ] 7.8 Red: only the replica that holds the leader lock queries Loki; a replica without the lock makes no Loki request and retries on its next cycle. Tested with a fake lock.
- [ ] 7.9 Red (integration): two ingesters against one PostgreSQL: exactly one holds the advisory lock; when its connection is closed, the other takes over and continues from the stored cursor without duplicates.
- [ ] 7.10 Red (integration): after a batch, the derived bot row (`first_seen`, `last_seen`, `sessions`, `max_stage`, `last_brand`, and the 20 most recent distinct usernames) equals the values recomputed from its sessions.
- [ ] 7.11 Green: the ingester: the polling loop, mapping, dedup, cursor, backoff, batch caps, derived rows and the leader lock.
- [ ] 7.12 Red: a `disconnect` line sets `ended_at` and `duration_ms` of its session from the record; a session without one keeps both `NULL`. A line from an address in `suppressed_ips` writes no row and increments the skipped count for reason `suppressed`. (Integration) a suppression committed while a batch is being written: the batch's `LOCK TABLE ... IN SHARE MODE` makes either the batch lines skipped or the operator's delete remove the rows the batch wrote.
- [ ] 7.13 Green: the `disconnect` handling and the suppression check inside the write transaction.

## 8. Retention (red, green)

- [ ] 8.1 Red: with an injected clock and the in-memory store, the daily job deletes events and sessions older than 365 days, then bots without sessions. An event 364 days old is kept; one 366 days old is deleted.
- [ ] 8.2 Red: the job runs once per 24 hours on the injected clock, and deletes in chunks of at most 10 000 rows.
- [ ] 8.3 Red (integration): after the deletion, a bot that still has sessions keeps its row, and its `sessions` count and `first_seen` match the retained sessions.
- [ ] 8.4 Green: the retention job, events before sessions.

## 9. HTTP API (red, green)

- [ ] 9.1 Red: `GET /v1/stats` without a range returns `200` with `range` `7d`; `range=24h` and `range=30d` return their steps; `range=1y`, an empty value and `range=7d&range=24h` return `400` with a JSON error body.
- [ ] 9.2 Red: successful responses carry `Content-Type: application/json; charset=utf-8` and `Vary: Origin`; statistics responses carry `Cache-Control: public, max-age=300`; bot list, bot detail and activity responses carry `Cache-Control: public, max-age=60`; error responses carry `Cache-Control: no-store`.
- [ ] 9.3 Red: an origin in `STRIX_ALLOWED_ORIGINS` gets `Access-Control-Allow-Origin` with that origin; an origin not in the list gets no CORS header but still gets the document; `POST`, `PUT` and `OPTIONS` return `405` with `Allow: GET, HEAD`; `HEAD` returns the headers only.
- [ ] 9.4 Red: when no last good value exists and the backend fails, `/v1/stats` returns `503` with the JSON error body and `Cache-Control: no-store`.
- [ ] 9.5 Red: `GET /healthz` returns `200`; `GET /readyz` returns `503` before the configuration, the migrations and the handler are wired, and `200` afterwards; neither is published by the public Ingress (checked in Kubernetes-FLUX).
- [ ] 9.6 Red: `GET /v1/bots` defaults to `sort=last_seen` and `limit=50`. An unknown `sort`, `stage` or `country` value, a `country` that is not two letters, a `limit` outside 1 to 100, a `q` longer than 64 characters, a malformed cursor and a repeated parameter each return `400` with a JSON error body.
- [ ] 9.7 Red: `nextCursor` is present when more bots exist and `null` on the last page; following the cursor returns the next items without repeats or gaps (fake store, including a new session between two requests).
- [ ] 9.8 Red: `GET /v1/bots/{ip}` returns `recentSessions` as session items, at most 20, newest first, each with at most 200 events in time order; a valid non-canonical address is served in canonical form; an address with a zone suffix or any non-IP text returns `400`; an unknown address returns `404` with `Cache-Control: no-store`.
- [ ] 9.9 Red: `GET /v1/activity` returns the newest sessions first as activity items (session item without `events`, plus `ip`, `country`, `asn`, `asOrg`), `limit` defaults to 50, and `limit` above 100 returns `400`.
- [ ] 9.10 Red: a schema test per endpoint (bot list, bot detail, session items, activity items) compares the JSON keys with the exact key sets in `design.md` and the honeypot-stats-api spec, so that no key is missing or added.
- [ ] 9.11 Red: a password-bearing login command returns `command` `login` and `text` `null`, and the password appears nowhere in the response.
- [ ] 9.12 Green: the handlers, the routing with `net/http` patterns, the parameter validation and the header rules.
- [ ] 9.13 Red: a suppressed address is absent from the bot list and the activity feed, returns `404` on the bot detail, and is not counted in `totals.uniqueSources`; `totals` from Mimir are not changed by suppression.
- [ ] 9.14 Green: the exclusion in the handlers and the statistics mapper, and the session item and activity item builders.

## 10. Application wiring, shutdown and live checks (red, green)

- [ ] 10.1 Red: an end-to-end test wires `httptest` fake Mimir and fake Loki servers and the in-memory store, serves the fixture data in `testdata/`, sends `GET /v1/stats?range=7d`, and compares the body with a golden file.
- [ ] 10.2 Red (integration): an end-to-end test runs the ingester against PostgreSQL and a fake Loki with fixture lines, then `GET /v1/bots` and `GET /v1/bots/{ip}` match golden files.
- [ ] 10.3 Red: a termination signal (sent through the context, not the OS) stops the server, the ingester and the retention job, lets an in-flight request finish, releases the leader lock and closes the pool, all within the ten-second limit.
- [ ] 10.4 Red: a log-capture test asserts that a request from a known address leaves no trace of that address in the log, and that ingestion logs contain counts only, never line content.
- [ ] 10.5 Verification (live, not a unit test): on staging data, `EXPLAIN (ANALYZE, BUFFERS)` of the bot list (each sort), bot detail, activity feed, the `uniqueSources` count and the retention deletes uses the indexes listed in `design.md`, section "Query plans". The plans are recorded in the code pull request.
- [ ] 10.6 Red: `strix suppress <ip> --reason <text>` rejects a non-canonical or invalid address, a missing or empty reason and a reason longer than 200 characters, each without changing the store; a valid call stores the suppression, deletes the rows of that address and prints only the counts; running it twice changes nothing.
- [ ] 10.7 Green: the `suppress` subcommand, dispatched before the server starts, using `STRIX_DATABASE_URL`.
- [ ] 10.8 Green: `cmd/strix/main.go` with `log/slog` JSON logging, migrations at start-up before readiness, the ingester and retention goroutines, and graceful shutdown.

## 11. Image and pipelines

- [ ] 11.1 Dockerfile: multi-stage build with `golang:1.26.11-alpine`, `CGO_ENABLED=0`, `-trimpath`, runtime `gcr.io/distroless/static-debian12:nonroot`, user `65532:65532`, `ENTRYPOINT ["/strix"]`. Verification: `docker build` succeeds, and `docker run --read-only` with the required variables serves `/healthz`.
- [ ] 11.2 CI: `go.yml` runs gofmt, `go vet ./...`, `go test ./...` and `go build ./cmd/...` on pull requests and on `main`. A second job `go-integration` runs `go test -tags integration -p 1 ./...` with Docker available for Testcontainers. Verification: both checks are green on the code pull request.
- [ ] 11.3 Image publishing: a `prototype-images` workflow (manual dispatch, tag `prototype-<sha>`) and a release job (version tag on a release) publish `onelitefeather/strix` through the same reusable docker-publish workflow as grus. Verification: the image is pushed and the signing step succeeds.

## 12. Open the code pull request

- [ ] 12.1 Open the code pull request from a branch of `main` with the title `feat(api): serve honeypot statistics and bot profiles`. The description follows the repository's pull request template, in English. It explains the per-bot view for reviewers, lists the golden query strings reviewed against the live check of task 4.7, and includes the test results and the query plans of task 10.5. It contains no file under `openspec/` and no session attribution line. Verification: `go`, `go-integration` and `pr-lint` are green, and `git diff --name-only main` shows no path starting with `openspec/`.
