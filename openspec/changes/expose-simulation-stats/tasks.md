# Tasks: expose-simulation-stats

**Ships as:** `feat(api)`. Proposal pull request `docs(openspec): propose expose-simulation-stats`; code pull request `feat(api): expose the simulated server in the stats`.

**Test runs:** unit tests run with `go test ./internal/stats/... ./internal/api/...` and need no network, no Mimir and no database. Every test builds its own fixture; the clock is the injected fake of `internal/clock`; no test sleeps. The service tests use the fake `Querier` of `internal/stats/fakes_test.go`. The handler test uses an `httptest` server that imitates the Prometheus HTTP API and answers by the query text. Format and vet with `gofmt -l` and `go vet ./...` before each push.

**Dependencies**

- Inbound from Lanius, change `measure-simulation`: the gauge `lanius_simulated_players{job="lanius"}` and the counter `lanius_simulation_interactions_total{job="lanius",kind=...}`. The unit tests do not need them; group 0 needs them on the live Mimir.
- Inbound from `add-stats-api`: `Service.Build`, the statistics cache, the error body and the handler. This change extends them and does not change their behaviour for the other fields.
- Deploy order (operator): launchpad with `show-simulated-server` is live before the Strix release that contains this change. Launchpad rejects unknown fields.
- The code pull request contains no file under `openspec/`. Checkboxes are ticked in a follow-up pull request.

## 0. Proposal and open questions

- [ ] 0.1 (manual) Open the proposal pull request `docs(openspec): propose expose-simulation-stats` from branch `docs/propose-expose-simulation-stats`. It contains only `openspec/changes/expose-simulation-stats/`. Merge it before group 1 starts. Verification: `openspec validate expose-simulation-stats --strict` passes on `main`.
- [ ] 0.2 (manual) Settle open questions 1, 2, 4 and 5 in `design.md` with the maintainer: the `null` curve steps against the contract's "integer", the failure behaviour, the sum of interactions over pods, and the staleness of `playersNow`. Write the answers into `design.md` in the proposal pull request, and tell launchpad about question 1.
- [ ] 0.3 (manual, needs Lanius on the live cluster) Run `lanius_simulated_players` and `lanius_simulation_interactions_total` against the live Mimir (Grafana MCP `query_prometheus`) and confirm the metric names, the label `kind`, that the gauge is absent when the simulation is off, and that the queries of `design.md` return samples. Record the result in `design.md`, table "Backend queries". Verification: every row of the table says "Yes" with the date.
- [ ] 0.4 (manual, needs data on the live Mimir) Measure the duration of the `30d` peak query on the live Mimir. If it exceeds the time the statistics build allows, stop and decide on a recording rule (Kubernetes-FLUX change) before group 3. Verification: the duration is written into `design.md` in the proposal pull request.

## 1. Query builders (red, green)

Pure functions of the job and the range; no backend.

- [ ] 1.1 Red: `BuildQueries("lanius", range24h)` contains `max(max_over_time(lanius_simulated_players{job="lanius"}[24h]))` as the peak expression and `max(max_over_time(lanius_simulated_players{job="lanius"}[1h]))` as the curve expression.
- [ ] 1.2 Red: the `playersNow` expression is `max(last_over_time(lanius_simulated_players{job="lanius"}[5m]))` for every range.
- [ ] 1.3 Red: the interactions expression is `sum by (kind) (increase(lanius_simulation_interactions_total{job="lanius"}[24h]))`, and for `7d` and `30d` the window is `[7d]` and `[30d]`.
- [ ] 1.4 Red: no simulation expression contains `sum(` over `lanius_simulated_players`.
- [ ] 1.5 Red: the job name is inserted as given, as for the existing queries (test with `job="other"`).
- [ ] 1.6 Green: add the simulation fields of `Queries` and their construction in `BuildQueries`. Verification: tests 1.1 to 1.5 pass and the existing query tests are unchanged.

## 2. Document shape (red, green)

- [ ] 2.1 Red: a `Document` with `Simulation` nil marshals `"simulation": null`.
- [ ] 2.2 Red: a `Simulation` with `PlayersNow` nil marshals `"playersNow": null`, and the object has exactly the keys `playersNow`, `playersPeak`, `points` and `interactions`.
- [ ] 2.3 Red: a `SimPoint` with `Players` nil marshals `"players": null`; keys are exactly `t` and `players`.
- [ ] 2.4 Red: `Interactions` marshals as a list of `{"key","count"}` objects in the order given.
- [ ] 2.5 Green: add the `Simulation` and `SimPoint` types and the field `Simulation *Simulation` with the JSON key `simulation`, placed after `trafficBasis`. Verification: tests 2.1 to 2.4 pass; the existing document tests are unchanged.

## 3. Building the simulation (red, green)

The service tests use the fake `Querier` of `fakes_test.go`, which answers each query text with a canned result, and the injected fake clock. Each test sets its own fakes.

- [ ] 3.1 Red: with no sample of the peak query, `Build` returns `simulation` nil and no error.
- [ ] 3.2 Red: with a peak sample of 98 and an instant sample of 47 for `playersNow`, `simulation.playersNow` is 47 and `playersPeak` is 98.
- [ ] 3.3 Red: with a peak sample but an empty `playersNow` query, `playersNow` is nil and `playersPeak` is still 98.
- [ ] 3.4 Red: `points` has the same length and the same `t` values as `series.points` for `24h`, `7d` and `30d`.
- [ ] 3.5 Red: a curve bucket without a sample has `players` nil; a bucket with a sample of 52 has `players` 52.
- [ ] 3.6 Red: the interactions with `mention` 12 and `whisper` 3 give the six entries in the fixed order, zeros for the other four.
- [ ] 3.7 Red: an increase of 2.6 for `reply` is reported as 3.
- [ ] 3.8 Red: a sample with an unknown `kind` (`other`) is left out and the array keeps six entries.
- [ ] 3.9 Red: a failed simulation query (fake returns an error for the curve expression) makes `Build` return an error and no document.
- [ ] 3.10 Red: the simulation queries are evaluated at the injected clock's `now`, so a clock set to 2026-12-09T18:00:00Z yields the curve points that start at its 24-hour window.
- [ ] 3.11 Green: implement the simulation part of `Build` and its helpers, using `toCount` for every integer and the existing series offset. Verification: tests 3.1 to 3.10 pass.

## 4. Handler, cache and errors (red, green)

- [ ] 4.1 Red: an `httptest` fake Mimir that answers the simulation queries with samples returns `GET /v1/stats?range=7d` with `simulation` as an object, and the body has no key other than the contract keys inside `simulation`.
- [ ] 4.2 Red: an `httptest` fake Mimir without any `lanius_simulated_players` sample returns `simulation: null` with status 200.
- [ ] 4.3 Red: a fake Mimir that answers HTTP 500 for the simulation query, with a last good document in the cache, returns status 200 and the last good `generatedAt`.
- [ ] 4.4 Red: the same failure with nothing cached returns 503 with the body `{"error": "statistics are temporarily unavailable"}` and `Cache-Control: no-store`.
- [ ] 4.5 Red: a second request for the same range within the fake clock's five minutes makes no simulation query (request log of the fake Mimir checked).
- [ ] 4.6 Red: after the fake clock moves five minutes and one second, the simulation queries are sent again.
- [ ] 4.7 Red: `withEmptyLists` gives `points` and `interactions` as `[]` and never `null` when `simulation` is present; `simulation.points` with no entries is `[]`.
- [ ] 4.8 Green: wire the simulation into `Build` and `withEmptyLists`; no change to the handler's status or cache code. Verification: tests 4.1 to 4.7 pass.

## 5. Verification before merge (manual)

- [ ] 5.1 (manual) Run `gofmt -l .`, `go vet ./...` and `go test ./...` in the code worktree; no failing test, no skipped test in `internal/stats`.
- [ ] 5.2 (manual) Deploy the code only after launchpad with `show-simulated-server` is live. On the live instance, request `GET /v1/stats?range=24h` and check `simulation`; confirm that `null` appears while the simulation is off and an object while it is on.
- [ ] 5.3 (manual) Confirm that the response of `GET /v1/stats` carries no fake player name and no chat text, by reading one live response.

## 6. Open the code pull request

- [ ] 6.1 (manual) Branch `feat/expose-simulation-stats` from the remote main branch, after the proposal pull request of group 0 is merged. Commit the implementation of groups 1 to 4 only, with no file under `openspec/`, and open the pull request titled `feat(api): expose the simulated server in the stats`, with no session attribution. Verification: `gh pr view` shows the title, and `git diff --name-only origin/main` lists no path under `openspec/`.
