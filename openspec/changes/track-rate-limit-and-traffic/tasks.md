# Tasks: track-rate-limit-and-traffic

**Ships as:** `feat(api)`. Proposal pull request `docs(openspec): propose track-rate-limit-and-traffic`; code pull request `feat(api): show rate-limited sources and traffic per bot`.

**Test runs:** unit tests run with `go test ./...` and need no database, no network and no firewall. Tests that need PostgreSQL carry the build tag `integration` and run through Testcontainers, locally through the slot runner: `heavy go test -tags integration -p 1 ./...`. Every test builds its own fixture; the poller and the cache take the injected fake clock; no test sleeps.

**Dependencies**

- Inbound from `measure-connection-traffic` (Lanius): the `disconnect` attributes `lanius.bytes_in` and `lanius.bytes_out` and the counter `lanius_bytes_total{direction}`. Group 6 and the peak in group 8 need them on the live cluster; the rest of the change does not.
- Inbound from `add-stats-api` and `add-bot-groups`: the `bots`, `sessions` and `suppressed_ips` tables, the `Suppress` and retention transactions, the cache, the error body and the leader loop. This change extends them and does not change their behaviour.
- Outbound to Kubernetes-FLUX: the Secret, the environment variables, the CA file mount, the NetworkPolicy egress rule to fw01, and the read-only OPNsense user. Those are operator steps in group 10 and are not part of the code pull request.
- The code pull request contains no file under `openspec/`. Checkboxes are ticked in a follow-up pull request.

## 0. Proposal and open questions

- [ ] 0.1 (manual) Open the proposal pull request `docs(openspec): propose track-rate-limit-and-traffic` from branch `docs/propose-rate-limit-and-traffic`. It contains only `openspec/changes/track-rate-limit-and-traffic/`. Merge it before group 1 starts. Verification: `openspec validate track-rate-limit-and-traffic --strict` passes on `main`.
- [ ] 0.2 (manual) Settle open questions 4, 5 and 6 in `design.md` with the maintainer and, for 2, the operator: the filter-reload behaviour (measured on fw01), the rule for rate-limited sources without a bot row, and the peak comparison per direction. Verification: the answers are written into `design.md` in the proposal pull request before the code pull request is opened.

## 1. OPNsense client (red, green)

The client is a Go type with the base URL, the alias, the key, the secret, the CA pool and the timeout as fields. Tests start an `httptest` server (TLS for the CA cases; the CA and the server certificate are generated in the test with the standard library and written into `t.TempDir()`). No test uses the network.

- [ ] 1.1 Red: `ListAlias` sends `GET /api/firewall/alias_util/list/lanius_abuse` with `rowCount=-1`, HTTP Basic authentication built from the key and secret, and `Accept: application/json`.
- [ ] 1.2 Red: a response `{"total":2,"rowCount":2,"current":1,"rows":[{"ip":"203.0.113.7"},{"ip":"2001:db8::9"}]}` returns the two addresses as `netip.Addr` values.
- [ ] 1.3 Red: an entry that is a network (`203.0.113.0/24`) is skipped and reported as skipped; it is not an error.
- [ ] 1.4 Red: an empty `rows` array is a successful empty membership, not an error.
- [ ] 1.5 Red: HTTP 401, 403, 404 (unknown alias) and 500 each return an error that names the alias and the status and does not contain the secret or the full URL.
- [ ] 1.6 Red: a response body that is not JSON, or lacks `rows`, is an error.
- [ ] 1.7 Red: a context deadline that is already expired makes the call return an error without a request reaching the server.
- [ ] 1.8 Red: with a CA file, the client trusts the server certificate issued by that CA; without it, the server's self-signed certificate is rejected; with `insecureSkipVerify`, it is accepted.
- [ ] 1.9 Green: implement `ListAlias`. Verification: tests 1.1 to 1.8 pass.

## 2. Configuration (red, green)

Configuration tests use an explicit map of environment values, not the process environment.

- [ ] 2.1 Red: with `STRIX_OPNSENSE_URL` unset, the rate-limit feature is disabled and no key, secret or CA value is required.
- [ ] 2.2 Red: with the URL set and `STRIX_OPNSENSE_API_KEY` or `STRIX_OPNSENSE_API_SECRET` missing, the configuration fails with an error that names the variable and not its value.
- [ ] 2.3 Red: the defaults are alias `lanius_abuse`, poll interval `60s`, insecure TLS `false`, link capacity `1000000000`; a poll interval below `10s` is an error.
- [ ] 2.4 Red: `STRIX_OPNSENSE_CA_FILE` pointing to a missing or unparsable file is a configuration error.
- [ ] 2.5 Red: `STRIX_OPNSENSE_INSECURE_SKIP_VERIFY=true` logs one warning at startup, captured through a test appender; the warning contains no secret.
- [ ] 2.6 Red: the URL with user information (`https://user:pass@host`) is rejected, so that credentials never sit in the URL.
- [ ] 2.7 Green: extend the configuration loader. Verification: tests 2.1 to 2.6 pass.

## 3. Membership diff and poller (red, green)

The poller takes a fake OPNsense client, a fake store that records its calls, a fake leader and the fake clock. The membership rules are pure functions over the open rows and the polled set, so most tests need no store at all.

- [ ] 3.1 Red: an address in the table with no open row gets one with `first_seen` and `last_seen` equal to the poll time and `left_at` `NULL`.
- [ ] 3.2 Red: an address that stays in the table moves only `last_seen`; no new row is created.
- [ ] 3.3 Red: an open row whose address is absent from a successful poll gets `left_at` equal to the poll time.
- [ ] 3.4 Red: an address that leaves and comes back gets a second row; the first keeps its `left_at`.
- [ ] 3.5 Red: a failed poll (client error) changes nothing: no row is opened, moved or closed, and the failure counter increases.
- [ ] 3.6 Red: a successful empty poll closes every open row.
- [ ] 3.7 Red: an address in `suppressed_ips` is never written to the history, and an open row of an address that is suppressed is removed by the suppression, not by the poller (tested with the fake store).
- [ ] 3.8 Red: the poller makes no client call when the replica does not hold the leader lock, and makes no call after the lock is lost.
- [ ] 3.9 Red: the poller runs at the configured interval on the fake clock: one call per interval, and no call before the first interval has passed.
- [ ] 3.10 Red: `rateLimitedSince` for an address with an open row equals the `first_seen` of that row; for an address with only closed rows it is `null`.
- [ ] 3.11 Green: implement the diff, the poller and the store interface used by it. Verification: tests 3.1 to 3.10 pass.

## 4. Migration `0003` (integration)

- [ ] 4.1 Red: migration `0003` applies on top of `0002` on an empty database and on a database with existing `bots` and `sessions` rows; existing rows get `NULL` bytes and keep all other values.
- [ ] 4.2 Red: a second open row for one address violates the partial unique index; a closed row next to an open row for the same address is accepted.
- [ ] 4.3 Red: `left_at` earlier than `first_seen` violates a CHECK constraint.
- [ ] 4.4 Green: write `0003_rate_limit_traffic.sql` with `rate_limit_history`, the partial unique index, the CHECK, nullable `sessions.bytes_in` and `sessions.bytes_out`, nullable `bots.bytes_in` and `bots.bytes_out`, and `sessions_started_at_idx`. Verification: tests 4.1 to 4.3 pass.

## 5. Store writes and reads (integration)

Each test creates its own schema through the migration runner and its own fixtures.

- [ ] 5.1 Red: a poll transaction with two new, one continuing and one leaving address writes exactly those changes; a repeated identical poll writes nothing new.
- [ ] 5.2 Red: a disconnect with bytes sets the session's bytes; the bot's totals increase by exactly that amount.
- [ ] 5.3 Red: the same batch replayed (same dedup key) does not increase the bot's totals a second time.
- [ ] 5.4 Red: a session without bytes keeps the bot's totals at `NULL` when no other session has bytes, and the bot's totals are the sum over its measured sessions otherwise.
- [ ] 5.5 Red: retention that deletes sessions older than 365 days subtracts their bytes from the bot in the same transaction; the bot's totals then equal the sum over its retained sessions.
- [ ] 5.6 Red: `Suppress` deletes the history rows of the suppressed address in the same transaction as its bot rows; a poll batch that races the suppression does not leave a row behind (the batch waits on the suppression, as the existing batch write does).
- [ ] 5.7 Red: the range totals sum only sessions that started within the range, exclude suppressed addresses and skip sessions without bytes; with no measured session in the range they return `NULL`.
- [ ] 5.8 Red: the stored counts of open rows exclude suppressed addresses.
- [ ] 5.8a Red: the retention sweep deletes stays whose `COALESCE(left_at, last_seen)` is older than 365 days and keeps newer ones.
- [ ] 5.9 Green: implement the transaction, the bytes update, the retention and suppression changes and the range sums. Verification: tests 5.1 to 5.8a pass.
- [ ] 5.10 Plan check: `EXPLAIN ANALYZE` of the range sums and of the open-row count on a seeded database (100 000 sessions) is recorded in the pull request description. Pass rule: the range sum executes within the pass rule the maintainer sets in `add-bot-groups` open question 1 (until then, 200 ms).

## 6. Ingest of traffic (unit)

- [ ] 6.1 Red: a `disconnect` record with `lanius.bytes_in` and `lanius.bytes_out` as JSON numbers yields the two values; as numeric strings it yields the same values.
- [ ] 6.2 Red: a disconnect record without the attributes yields `NULL` for both, and no error.
- [ ] 6.3 Red: a negative value, a non-number, or a value above `2^63-1` yields `NULL` for that value and increments a counted, logged rejection; the line is not dropped.
- [ ] 6.4 Red: a non-disconnect event never carries bytes into the session.
- [ ] 6.5 Green: read the two attributes in the parser and add them to the session write. Verification: tests 6.1 to 6.4 pass.

## 7. HTTP: bot fields, detail and filter (unit)

API tests use the fake store from `add-stats-api` and assert field names, types and the error body. Golden files are updated in the same commit.

- [ ] 7.1 Red: a bot item carries `rateLimited`, `rateLimitedSince`, `bytesIn` and `bytesOut`; a bot with an open row has `rateLimited` `true` and `rateLimitedSince` equal to the row's `first_seen` in the `firstSeen` format.
- [ ] 7.2 Red: a bot without an open row has `rateLimited` `false` and `rateLimitedSince` `null`.
- [ ] 7.3 Red: `bytesIn` and `bytesOut` are `null` when the bot has no measured session and integers otherwise.
- [ ] 7.4 Red: `GET /v1/bots/{ip}` carries the same bot fields, and each session carries `bytesIn` and `bytesOut` (integer or `null`).
- [ ] 7.5 Red: `GET /v1/bots?rate_limited=true` passes the filter to the store and returns only rate-limited bots (fake store).
- [ ] 7.6 Red: `rate_limited=false`, `rate_limited=yes` and a repeated `rate_limited` answer 400 with the error body and make no store call.
- [ ] 7.7 Red: the filter combines with `stage` and `asn` as an AND in the store call.
- [ ] 7.8 Green: extend the views, the query validation and the store filter. Verification: tests 7.1 to 7.7 pass.

## 8. HTTP: statistics and peak (unit)

- [ ] 8.1 Red: `GET /v1/stats` carries `totals.bytesIn`, `totals.bytesOut` (integer or `null`), `rateLimitedSources` (integer), `peakBitsPerSecond` (integer or `null`), `linkCapacityBitsPerSecond` (the configured value) and `trafficBasis` (`payload-estimate`).
- [ ] 8.2 Red: with the feature disabled, `rateLimitedSources` is `0` and the rate-limit fields of the bot views are `false` and `null`, and the response is still 200.
- [ ] 8.3 Red: the fake Mimir client receives the instant query `max_over_time(sum(rate(lanius_bytes_total[5m]))[24h:5m]) * 8` for range `24h` (and `7d`, `30d` in their own cases); the result is rounded to the nearest integer.
- [ ] 8.4 Red: an empty Mimir result gives `peakBitsPerSecond` `null`, not `0`.
- [ ] 8.5 Red: a Mimir error keeps the rest of the document and gives `peakBitsPerSecond` `null`; the response is 200 and the stale-on-error rule of `stats-caching` applies to the peak like the other stats values.
- [ ] 8.6 Green: add the fields, the peak query and the link capacity to the statistics document. Verification: tests 8.1 to 8.5 pass.

## 9. Metric and internal endpoint (unit)

- [ ] 9.1 Red: `GET /metrics` returns the Prometheus text format with the three series of `design.md` decision 5, and the counter `strix_opnsense_polls_total{result="error"}` increases after a failed poll (fake clock and fake client).
- [ ] 9.2 Red: the metric output contains no address, no secret and no URL.
- [ ] 9.3 Red: `/metrics` is not part of the public route list; the test asserts that the public router does not register it when the internal listener is used.
- [ ] 9.4 Green: implement the text writer and register the endpoint on the internal listener. Verification: tests 9.1 to 9.3 pass.

## 10. Operations (manual, live checks)

- [ ] 10.1 (manual) On fw01, verify `GET /api/firewall/alias_util/list/lanius_abuse?rowCount=-1` with a test key returns every row of the table. Record the response shape and the privilege the key needs in `design.md`, "Verified facts". Verification: a row count matches `pfctl -t lanius_abuse -T show` on the firewall.
- [ ] 10.2 (manual) Confirm open question 2: which OPNsense privilege the read-only user needs, and whether it can still change the alias. Record the result; if the key can change the alias, store it only in the Secret and note the risk in the pull request.
- [ ] 10.3 (manual) Run the Mimir query of decision 7 against the live Mimir for the 24h, 7d and 30d ranges, after `measure-connection-traffic` is deployed, and record that the result is a number or `null` for each range.
- [ ] 10.4 (manual) Kubernetes-FLUX: create the Secret with the key and secret, mount the CA file, add the environment variables, the egress NetworkPolicy to fw01 and the scrape of `/metrics` from inside the cluster. The public route does not change.
- [ ] 10.5 (manual) Filter reload check (open question 4): reload the filter on fw01 in a test window and record whether `lanius_abuse` entries survive. Record the result in `design.md`.

## 11. Code pull request

- [ ] 11.1 Open the code pull request `feat(api): show rate-limited sources and traffic per bot` from the branch that carries groups 1 to 9, based on the remote main branch that contains the merged proposal. It contains no file under `openspec/`. Its description states the traffic figures as estimates, lists the operator steps of group 10 that it depends on, and records the results of tasks 5.10, 10.1 and 10.3.
