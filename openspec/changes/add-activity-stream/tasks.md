# Tasks: add-activity-stream

**Ships as:** `feat(api)`. Proposal pull request `docs(openspec): propose add-activity-stream`; code pull request `feat(api): stream bot activity as server-sent events`.

**Test runs:** unit tests run with `go test ./...` and need no database, no network and no sleep. Every time-dependent test injects a fake clock and a fake ticker. The integration test carries the build tag `integration`, starts PostgreSQL through Testcontainers and runs locally through the slot runner: `heavy go test -tags integration -p 1 ./...`.

**Dependencies**

- Requires `add-stats-api` (code merged): the bot-list item query, the `suppressed_ips` table, the ingester and the configuration package.
- Inbound from Kubernetes-FLUX: the tunnel Ingress already routes the prefix `/v1/activity`, which covers `/v1/activity/stream`. The Deployment sets `STRIX_INGEST_INTERVAL=5s` and a `terminationGracePeriodSeconds` of at least 15 seconds (task group 8).
- Outbound to launchpad `add-threat-grouping`: the stream contract in `specs/bot-activity-stream/spec.md`. The page falls back to polling `GET /v1/bots` when the stream answers an error.
- The proposal pull request is merged before the code pull request is opened. The code pull request contains no file under `openspec/`. Checkboxes are ticked in a follow-up pull request.

## 0. Proposal

- [ ] 0.1 (manual) Open and merge the proposal pull request `docs(openspec): propose add-activity-stream` from branch `docs/propose-add-activity-stream`. It contains only `openspec/changes/add-activity-stream/`. Verification: `openspec validate add-activity-stream --strict` passes on `main`.

## 1. Configuration (red, green)

- [ ] 1.1 Red: table-driven test of the configuration read from an injected lookup function: `STRIX_INGEST_INTERVAL` defaults to `5s`, rejects `1s` and `61s`, accepts `2s` and `60s`; `STRIX_STREAM_MAX` defaults to `500` and rejects `0`; `STRIX_STREAM_MAX_PER_IP` defaults to `4` and rejects `0`; `STRIX_TRUSTED_PROXIES` is a comma-separated list of CIDRs, defaults to loopback and the private ranges, and rejects an entry that is not a CIDR. Each error names the variable.
- [ ] 1.2 Green: the new fields and validation in the `config` package.

## 2. Broker: fan-out, coalescing, overflow and shutdown (red, green)

All tests use an injected clock and ticker, fake loaders and in-memory subscribers. No test sleeps.

- [ ] 2.1 Red: a change for one address is delivered to every subscriber of the broker.
- [ ] 2.2 Red: three changes for one address within one second produce one delivery at the end of that second, carrying the newest state (fake clock advanced by the test).
- [ ] 2.3 Red: changes for two addresses in the same second produce one delivery each.
- [ ] 2.4 Red: a change for a suppressed address produces no delivery (the loader returns no item for it).
- [ ] 2.5 Red: a subscriber whose buffer holds 64 undelivered events is removed and its channel is closed when the 65th event arrives; the other subscribers receive all 65 events.
- [ ] 2.6 Red: closing the broker closes every subscriber channel and rejects further subscriptions with a typed error.
- [ ] 2.7 Red: the per-replica limit admits `STRIX_STREAM_MAX` subscriptions and rejects the next one; releasing one admits another.
- [ ] 2.8 Red: the per-address limit admits 4 subscriptions from one address and rejects the fifth; other addresses are unaffected; a release frees the slot.
- [ ] 2.9 Red: the event sequence numbers are strictly increasing across deliveries on one broker.
- [ ] 2.10 Green: the broker, subscriber, per-address limiter and sequence counter, standard library only.

## 3. Notification batches and loader (red, green)

- [ ] 3.1 Red: 700 notifications for 650 distinct addresses within one cycle issue two loader calls, with 500 and 150 addresses, and each address appears at most once per call.
- [ ] 3.2 Red: a notification for an address with no session produces no item and no delivery.
- [ ] 3.3 Red: the listener loss closes every local subscriber and the listener is restarted after the backoff (fake clock; the backoff schedule is asserted, not waited for).
- [ ] 3.4 Green: the batching listener loop over an injected notification source and an injected loader.

## 4. Ingester notifies inside the batch transaction (red, green)

- [ ] 4.1 Red: the fake transaction records the order of calls: the inserts of a batch, then one `pg_notify` per distinct address, then the commit. A batch with two sessions of one address sends one notification.
- [ ] 4.2 Red: a batch whose insert fails sends no notification and does not commit.
- [ ] 4.3 Green: the notify call in the existing batch writer.

## 5. HTTP handler with httptest (red, green)

- [ ] 5.1 Red: `GET /v1/activity/stream` answers `200` with `Content-Type: text/event-stream`, `Cache-Control: no-store`, `X-Accel-Buffering: no` and a first line `retry: 3000`.
- [ ] 5.2 Red: `POST` answers `405` with a JSON error body.
- [ ] 5.3 Red: an `Origin` on the allowlist is echoed in `Access-Control-Allow-Origin` with `Vary: Origin`; an `Origin` not on the allowlist answers `403` with a JSON body and opens no stream; a request without `Origin` is served without CORS headers.
- [ ] 5.4 Red: a fifth stream from one address answers `429`, `Retry-After: 30` and a JSON body; a replica over `STRIX_STREAM_MAX` answers `429`.
- [ ] 5.5 Red: `CF-Connecting-IP` is used only when the peer is inside `STRIX_TRUSTED_PROXIES`; from an untrusted peer the peer address counts toward the per-address limit.
- [ ] 5.6 Red: with a fake ticker, one tick writes exactly one `: ping` comment followed by a blank line; no tick writes none.
- [ ] 5.7 Red: a `bot` event's `data` equals, byte for byte, the JSON of the `GET /v1/bots` item for that address (golden test shared with the bot-list mapper).
- [ ] 5.8 Red: a request with `Last-Event-ID: 12` receives the same body as one without the header and no past events.
- [ ] 5.9 Red: a request during shutdown answers `503` with `Retry-After: 5` and a JSON body.
- [ ] 5.10 Red: the handler returns within the test when the broker closes the subscriber (channel closed, no leaked goroutine).
- [ ] 5.11 Green: the handler, with the origin check, the limits, the heartbeat from the injected ticker and the shutdown path.

## 6. Integration: LISTEN/NOTIFY against PostgreSQL (red, green)

Build tag `integration`. Testcontainers PostgreSQL, one fresh database per test. Run locally with `heavy go test -tags integration -p 1 ./...`.

- [ ] 6.1 Red: a `pg_notify` sent on one connection reaches a `LISTEN` connection that is separate from the pool.
- [ ] 6.2 Red: a `pg_notify` in a transaction that is rolled back is not delivered.
- [ ] 6.3 Red: two listeners (simulating two replicas) on the same database both receive the notification from one committed batch, and each loads the same item through the address query.
- [ ] 6.4 Red: the address query returns no item for a suppressed address (inserted into `suppressed_ips` in the test).
- [ ] 6.5 Green: the listener and the address query, as used by the replica.

## 7. Implementation check

- [ ] 7.1 `go test ./...` and `go test -tags integration -p 1 ./...` (through `heavy`) pass; `gofmt -l .` prints nothing; `go vet ./...` passes.
- [ ] 7.2 No file under `openspec/` is changed by the code pull request.

## 8. Live verification (manual, after the release that contains the code)

- [ ] 8.1 (manual) Deploy with `STRIX_INGEST_INTERVAL=5s` and `terminationGracePeriodSeconds` of at least 15 seconds in Kubernetes-FLUX. Verification: `kubectl -n lanius get deploy strix -o yaml` shows both values.
- [ ] 8.2 (manual) Stream through the public hostname with `curl -N https://api-lanius.onelitefeather.net/v1/activity/stream`. Verification: the `: ping` line arrives every 25 seconds, and the stream stays open for at least 120 seconds without a cut. This also checks that the tunnel does not buffer `text/event-stream`.
- [ ] 8.3 (manual) Measure the end-to-end latency: trigger a honeypot connection, record the time of the event in Loki and the time of the `bot` event on the stream. Verification: the difference is recorded in the code pull request and is within 10 to 20 seconds; if it is not, the open question in `design.md` is raised with the maintainer.
- [ ] 8.4 (manual) Check the replica behaviour: open a stream on each replica (through two port-forwards) and confirm each receives events for a change made by the ingester on the other replica.
- [ ] 8.5 (manual) Check the origin rule through the tunnel: `curl -i -H 'Origin: https://example.org' …/v1/activity/stream` answers `403`.

## 9. Code pull request

- [ ] 9.1 Open the code pull request `feat(api): stream bot activity as server-sent events` from the implementation branch against `main`. Verification: the pull request title passes the Conventional Commits check and the `go` and `pr-lint` checks pass.
