# Tasks: track-rate-limit-and-traffic

**Ships as:** `feat(api)`. Proposal pull request `docs(openspec): propose track-rate-limit-and-traffic`; code pull request `feat(api): manage escalating rate-limit bans and show traffic per bot`.

**Test runs:** unit tests run with `go test ./...` and need no database, no network and no firewall. Tests that need PostgreSQL carry the build tag `integration` and run through Testcontainers, locally through the slot runner: `heavy go test -tags integration -p 1 ./...`. The reconciler tests use an `httptest` server that imitates the OPNsense alias utility; no test touches a real firewall. Every test builds its own fixture; the poller, the escalation and the cache take the injected fake clock; no test sleeps.

**Dependencies**

- Inbound from `measure-connection-traffic` (Lanius): the `disconnect` attributes `lanius.bytes_in` and `lanius.bytes_out` and the counter `lanius_bytes_total{direction}`. Group 7 and the peak in group 9 need them on the live cluster; the rest of the change does not.
- Inbound from `add-stats-api` and `add-bot-groups`: the `bots`, `sessions` and `suppressed_ips` tables, the `Suppress` and retention transactions, the cache, the error body and the leader loop. This change extends them and does not change their behaviour.
- Outbound to Kubernetes-FLUX: the Secret, the environment variables, the CA file mount, the NetworkPolicy egress rule to `10.200.2.1:443` only, and the OPNsense API user with list, add and delete on `lanius_abuse`. Those are operator steps in group 10 and are not part of the code pull request.
- The code pull request contains no file under `openspec/`. Checkboxes are ticked in a follow-up pull request.

## 0. Proposal and open questions

- [ ] 0.1 (manual) Open the proposal pull request `docs(openspec): propose track-rate-limit-and-traffic` from branch `docs/escalating-bans`. It contains only `openspec/changes/track-rate-limit-and-traffic/`. Merge it before group 1 starts. Verification: `openspec validate track-rate-limit-and-traffic --strict` passes on `main`.
- [ ] 0.2 (manual) Settle open questions 2, 3, 4, 5 and 6 in `design.md` with the maintainer and, for 2, 3 and 4, the operator: the privilege of the API user (2), paging (3), the filter-reload measurement on fw01 (4), the rule for sources without a bot row (5) and the peak comparison per direction (6). Question 8 is closed in `design.md` (privacy wording). Verification: the answers are written into `design.md` in the proposal pull request before the code pull request is opened.

## 1. OPNsense client (red, green)

The client is a Go type with the base URL, the alias, the key, the secret, the CA pool and the timeout as fields. Tests start an `httptest` server (TLS for the CA cases; the CA and the server certificate are generated in the test with the standard library and written into `t.TempDir()`). No test uses the network.

- [ ] 1.1 Red: `ListAlias` sends `GET /api/firewall/alias_util/list/lanius_abuse` with `rowCount=-1`, HTTP Basic authentication built from the key and secret, and `Accept: application/json`.
- [ ] 1.2 Red: a response `{"total":2,"rowCount":2,"current":1,"rows":[{"ip":"203.0.113.7"},{"ip":"2001:db8::9"}]}` returns the two addresses as `netip.Addr` values.
- [ ] 1.3 Red: an entry that is a network (`203.0.113.0/24`) is skipped and reported as skipped; it is not an error.
- [ ] 1.4 Red: an empty `rows` array is a successful empty membership, not an error.
- [ ] 1.5 Red: HTTP 401, 403, 404 (unknown alias) and 500 each return an error that names the alias and the status and does not contain the secret or the full URL.
- [ ] 1.6 Red: a response body that is not JSON, or lacks `rows`, is an error.
- [ ] 1.7 Red: `AddAddress` sends `POST /api/firewall/alias_util/add/lanius_abuse` with the form field `address=203.0.113.7` (form-encoded, not JSON), with the same Basic authentication.
- [ ] 1.8 Red: `RemoveAddress` sends `POST /api/firewall/alias_util/delete/lanius_abuse` with the form field `address`; `AddAddress` and `RemoveAddress` return success only for a body `{"status":"done"}`; `{"status":"failed"}` and an HTTP 200 without `status` are errors.
- [ ] 1.9 Red: `AddAddress` and `RemoveAddress` with a value that is not an IP address (`203.0.113.0/24`, `example.com`, an empty string) send no request and return an error.
- [ ] 1.10 Red: a context deadline that is already expired makes each call return an error without a request reaching the server.
- [ ] 1.11 Red: with a CA file, the client trusts the server certificate issued by that CA; without it, the server's self-signed certificate is rejected; with `insecureSkipVerify`, it is accepted.
- [ ] 1.12 Red: the client has no other method; a test asserts that the paths the fake server receives during a full reconciliation run, including a re-add, are exactly the list, add and delete paths, and that `flush` is never called.
- [ ] 1.13 Green: implement `ListAlias`, `AddAddress` and `RemoveAddress`. Verification: tests 1.1 to 1.12 pass.

## 2. Escalation schedule (red, green)

Pure functions with an injected clock where time is involved; no store, no network.

- [ ] 2.1 Red: with the default schedule `1h,6h,24h,168h,720h`, offense numbers 1 to 5 give 1 h, 6 h, 24 h, 7 d and 30 d.
- [ ] 2.2 Red: offense numbers 6 and 40 give 30 d.
- [ ] 2.3 Red: the offense number is 1 plus the count of detections inside the lookback window: detections exactly at `now - lookback` are outside, detections one second later are inside.
- [ ] 2.4 Red: an address whose last detection was 31 days ago (lookback 30 d) gets offense number 1 again.
- [ ] 2.5 Red: a schedule that is empty, contains a zero or negative duration, or is not in Go duration syntax is a configuration error that names the variable.
- [ ] 2.6 Red: `ban_until` is `detected_at` plus the duration; a test with an injected clock checks the exact timestamp.
- [ ] 2.7 Green: implement the schedule parser, the duration lookup and the offense-number calculation. Verification: tests 2.1 to 2.6 pass.

## 3. Configuration (red, green)

Configuration tests use an explicit map of environment values, not the process environment.

- [ ] 3.1 Red: with `STRIX_OPNSENSE_URL` unset, the rate-limit feature is disabled and no key, secret or CA value is required.
- [ ] 3.2 Red: with the URL set and `STRIX_OPNSENSE_API_KEY` or `STRIX_OPNSENSE_API_SECRET` missing, the configuration fails with an error that names the variable and not its value.
- [ ] 3.3 Red: the defaults are alias `lanius_abuse`, poll interval `60s`, insecure TLS `false`, schedule `1h,6h,24h,168h,720h`, lookback `720h`, link capacity `1000000000`; a poll interval below `10s` is an error.
- [ ] 3.4 Red: `STRIX_OPNSENSE_CA_FILE` pointing to a missing or unparsable file is a configuration error.
- [ ] 3.5 Red: `STRIX_OPNSENSE_INSECURE_SKIP_VERIFY=true` logs one warning at startup, captured through a test appender; the warning contains no secret.
- [ ] 3.6 Red: the URL with user information (`https://user:pass@host`) is rejected, so that credentials never sit in the URL.
- [ ] 3.7 Green: extend the configuration loader. Verification: tests 3.1 to 3.6 pass.

## 4. Reconciler (red, green)

The reconciler takes the OPNsense client (an `httptest` server that serves a mutable table and records every request), a fake store that records its calls, a fake leader and the fake clock. Each test sets the table and the clock, runs one cycle, and asserts both the store calls and the requests the server received.

- [ ] 4.1 Red: a new address in the table gets one offense with `detected_at` equal to the poll time, `offense_number` 1 and `ban_until` one hour later; no removal request is sent.
- [ ] 4.2 Red: an address with an active open offense that is still listed gets no new offense and no request.
- [ ] 4.3 Red: an offense whose `ban_until` has passed and whose address is listed gets one delete request for that address; on `status` `done` the offense gets `released_at` and `released_by` `expiry`.
- [ ] 4.4 Red: an expired offense whose address is no longer listed gets `released_at` and no delete request.
- [ ] 4.5 Red: an expired offense whose delete request answers `status` `failed` stays open, is counted as a removal error, and the address stays listed on the server.
- [ ] 4.6 Red: after the server recovers, the next cycle retries the delete and closes the offense (request sequence checked).
- [ ] 4.7 Red: a poll that answers HTTP 500 or times out changes nothing: no offense is recorded, no offense is released, no delete request is sent, and the failure is counted.
- [ ] 4.8 Red: an unparsable poll response (not JSON, no `rows`) changes nothing, as 4.7.
- [ ] 4.9 Red: a filter reload has cleared the table: an open offense with `ban_until` in the future whose address is not listed gets one add request for that address; on `status` `done` the offense stays open, no removal request is sent, and `strix_rate_limit_bans_not_enforced` is 0.
- [ ] 4.9a Red: the same reload with an add that answers `status` `failed` keeps the offense open, counts the failure in `strix_opnsense_readds_total{result="error"}`, keeps the gauge at 1, and retries the add in the next cycle (request sequence checked).
- [ ] 4.10 Red: rollout: the first cycle on a table with `203.0.113.7` and `198.51.100.9` and no offenses records both as offense 1 detected at that first poll.
- [ ] 4.11 Red: a network entry (`203.0.113.0/24`) is skipped and gets no offense; a log line counts the skipped entries.
- [ ] 4.12 Red: a suppressed address listed on the server gets its offense recorded and, after its ban expires, its delete request is sent; the public read in the fake store excludes it from `rateLimitedSources`.
- [ ] 4.13 Red: a replica without the leader lock sends no request and writes nothing; a replica that loses the lock during a cycle writes nothing after the loss.
- [ ] 4.14 Red: with the fake clock, one poll per interval: no call before the first interval has passed, and exactly one call per interval after it.
- [ ] 4.15 Red: the request log of a full run contains only the list and the delete paths, and the address of each delete request is a valid IP address.
- [ ] 4.16 Green: implement the cycle, the store interface and the poller. Verification: tests 4.1 to 4.15 and 4.9a pass.

## 5. Migration `0003` (integration)

- [ ] 5.1 Red: migration `0003` applies on top of `0002` on an empty database and on a database with existing `bots` and `sessions` rows; existing rows get `NULL` bytes and keep all other values.
- [ ] 5.2 Red: a second open offense for one address violates the partial unique index on `ip WHERE released_at IS NULL`; a released offense next to an open one for the same address is accepted.
- [ ] 5.3 Red: `released_at` earlier than `detected_at`, and `ban_until` not after `detected_at`, each violate a CHECK constraint.
- [ ] 5.4 Red: `released_by` accepts only `expiry`, `manual` or `NULL` (CHECK constraint).
- [ ] 5.5 Green: write `0003_rate_limit_traffic.sql` with `rate_limit_offenses`, the partial unique index, the CHECK constraints, nullable `sessions.bytes_in` and `sessions.bytes_out`, nullable `bots.bytes_in` and `bots.bytes_out`, and `sessions_started_at_idx`. Verification: tests 5.1 to 5.4 pass.

## 6. Store writes and reads (integration)

Each test creates its own schema through the migration runner and its own fixtures.

- [ ] 6.1 Red: one reconciliation transaction with two new offenses, one expiry and one release writes exactly those changes; a repeated identical cycle writes nothing new.
- [ ] 6.2 Red: `offense_number` counts only offenses within the lookback window, read in the same transaction as the insert, so two concurrent inserts for one address cannot both get the same number (the second waits or fails on the unique index).
- [ ] 6.3 Red: the manual unban sets `released_at` and `released_by` `manual` and keeps the row; a second unban of the same address changes nothing.
- [ ] 6.4 Red: retention deletes offenses whose `COALESCE(released_at, ban_until)` is older than 365 days and keeps newer ones.
- [ ] 6.5 Red: a disconnect with bytes sets the session's bytes; the bot's totals increase by exactly that amount.
- [ ] 6.6 Red: the same batch replayed (same dedup key) does not increase the bot's totals a second time; a session without bytes keeps the bot's totals at `NULL` when no other session has bytes.
- [ ] 6.7 Red: retention that deletes sessions older than 365 days subtracts their bytes from the bot in the same transaction, and the range totals (`totals.bytesIn`, `totals.bytesOut`) sum only sessions that started within the range, not suppressed, with a value; with none they return `NULL`.
- [ ] 6.8 Plan check: `EXPLAIN ANALYZE` of the range sums and of the open-offense count (`released_at IS NULL AND ban_until > now`) on a seeded database (100 000 sessions) is recorded in the pull request description. Pass rule: the range sum executes within the pass rule the maintainer sets in `add-bot-groups` open question 1 (until then, 200 ms).
- [ ] 6.9 Green: implement the transaction, the offense queries, the bytes update, the retention changes and the range sums. Verification: tests 6.1 to 6.7 pass.

## 7. Ingest of traffic (unit)

- [ ] 7.1 Red: a `disconnect` record with `lanius.bytes_in` and `lanius.bytes_out` as JSON numbers yields the two values; as numeric strings it yields the same values.
- [ ] 7.2 Red: a disconnect record without the attributes yields `NULL` for both, and no error.
- [ ] 7.3 Red: a negative value, a non-number, or a value above `2^63-1` yields `NULL` for that value and increments a counted, logged rejection; the line is not dropped.
- [ ] 7.4 Red: a non-disconnect event never carries bytes into the session.
- [ ] 7.5 Green: read the two attributes in the parser and add them to the session write. Verification: tests 7.1 to 7.4 pass.

## 8. HTTP: bot fields, detail and filter (unit)

API tests use the fake store from `add-stats-api` and assert field names, types and the error body. Golden files are updated in the same commit.

- [ ] 8.1 Red: a bot item carries `rateLimited`, `rateLimitedSince`, `rateLimitedUntil`, `rateLimitOffenses`, `bytesIn` and `bytesOut`; a bot with an active open offense has `rateLimited` `true`, `rateLimitedSince` equal to the offense's `detected_at` and `rateLimitedUntil` equal to its `ban_until`, in the timestamp format of `firstSeen`.
- [ ] 8.2 Red: a bot whose only offenses are released or expired-and-released has `rateLimited` `false`, `rateLimitedSince` `null` and `rateLimitedUntil` `null`; `rateLimitOffenses` counts them when they are inside the window.
- [ ] 8.3 Red: `bytesIn` and `bytesOut` are `null` when the bot has no measured session and integers otherwise.
- [ ] 8.4 Red: `GET /v1/bots/{ip}` carries the same bot fields, and each session carries `bytesIn` and `bytesOut` (integer or `null`).
- [ ] 8.5 Red: `GET /v1/bots?rate_limited=true` passes the filter to the store and returns only rate-limited bots (fake store).
- [ ] 8.6 Red: `rate_limited=false`, `rate_limited=yes` and a repeated `rate_limited` answer 400 with the error body and make no store call.
- [ ] 8.7 Red: the filter combines with `stage` and `asn` as an AND in the store call.
- [ ] 8.8 Red: a suppressed address is never reported with `rateLimited` `true`, even when its offense is open.
- [ ] 8.9 Green: extend the views, the query validation and the store filter. Verification: tests 8.1 to 8.8 pass.

## 9. HTTP: statistics and peak (unit)

- [ ] 9.1 Red: `GET /v1/stats` carries `totals.bytesIn`, `totals.bytesOut` (integer or `null`), `rateLimitedSources` (integer), `peakBitsPerSecond` (integer or `null`), `linkCapacityBitsPerSecond` (the configured value) and `trafficBasis` (`payload-estimate`).
- [ ] 9.2 Red: `rateLimitedSources` counts open offenses with `ban_until` in the future, excluding suppressed addresses, and is read from the store, not from the firewall (the fake OPNsense server receives no request during the call).
- [ ] 9.3 Red: with the feature disabled, `rateLimitedSources` is `0` and the rate-limit fields of the bot views are `false` and `null`, and the response is still 200.
- [ ] 9.4 Red: the fake Mimir client receives the instant query `max_over_time(sum(rate(lanius_bytes_total[5m]))[24h:5m]) * 8` for range `24h` (and `7d`, `30d` in their own cases); the result is rounded to the nearest integer.
- [ ] 9.5 Red: an empty Mimir result gives `peakBitsPerSecond` `null`, not `0`.
- [ ] 9.6 Red: a Mimir error keeps the rest of the document and gives `peakBitsPerSecond` `null`; the response is 200 and the stale-on-error rule of `stats-caching` applies to the peak like the other stats values.
- [ ] 9.7 Green: add the fields, the peak query and the link capacity to the statistics document. Verification: tests 9.1 to 9.6 pass.

## 10. Operations (manual, live checks)

- [ ] 10.1 (manual) On fw01, with a test key: `GET /api/firewall/alias_util/list/lanius_abuse?rowCount=-1` returns every row of the table (count matches `pfctl -t lanius_abuse -T show`), and `POST /api/firewall/alias_util/delete/lanius_abuse` with form field `address` removes exactly one test entry and answers `status` `done`. Record the response shapes and the privilege the key needs in `design.md`, "Verified facts".
- [ ] 10.2 (manual) Open question 2: read the privilege that covers `/api/firewall/alias_util/*` on fw01 for the key's user (effective privileges). The key needs list, add and delete on `lanius_abuse`; record whether the same privilege also allows add, delete or flush on other aliases. If it does, note the risk in the pull request and keep the key only in the Secret.
- [ ] 10.3 (manual) Run the Mimir query of design decision 10 against the live Mimir for the 24h, 7d and 30d ranges, after `measure-connection-traffic` is deployed, and record that the result is a number or `null` for each range.
- [ ] 10.4 (manual) Kubernetes-FLUX: create the Secret with the key and secret, mount the CA file, add the environment variables, the egress NetworkPolicy to `10.200.2.1:443` only, and the scrape of `/metrics` from inside the cluster. The public route does not change.
- [ ] 10.5 (manual) Filter reload check (open question 4): reload the filter on fw01 in a test window and record how long `lanius_abuse` stays empty and whether the re-add restores every active ban. Record the result in `design.md`.

## 11. Metric and CLI (unit)

- [ ] 11.1 Red: `GET /metrics` returns the Prometheus text format with the six series of `design.md` decision 8; `strix_opnsense_polls_total{result="error"}`, `strix_opnsense_removals_total{result="error"}` and `strix_opnsense_readds_total{result="error"}` increase after a failed poll, removal or re-add (fake clock and fake server).
- [ ] 11.2 Red: the metric output contains no address, no secret and no URL.
- [ ] 11.3 Red: `/metrics` is not part of the public route list; the test asserts that the public router does not register it.
- [ ] 11.4 Red: `strix unban <ip>` on an open offense calls the delete request once, sets `released_at` and `released_by` `manual` on success, and writes nothing and exits non-zero when the delete answers `failed`.
- [ ] 11.5 Red: `strix unban` with an invalid address exits non-zero and sends no request.
- [ ] 11.6 Red: `strix ban <ip> --duration 24h` sends one add request for the address and inserts one offense with `ban_until` now plus 24 h (fake clock); when the add answers `status` `failed`, it exits non-zero and writes no row.
- [ ] 11.7 Green: implement the metric writer, the internal endpoint and the subcommands. Verification: tests 11.1 to 11.6 pass.

## 12. Code pull request

- [ ] 12.1 Open the code pull request `feat(api): manage escalating rate-limit bans and show traffic per bot` from the branch that carries groups 1 to 9 and 11, based on the remote main branch that contains the merged proposal. It contains no file under `openspec/`. Its description states the traffic figures as estimates, lists the operator steps of group 10 that it depends on, records the results of tasks 6.8, 10.1, 10.2 and 10.3, and states the key scope (list, add and delete on `lanius_abuse`) that the deployment uses.
