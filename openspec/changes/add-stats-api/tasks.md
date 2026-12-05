# Tasks: add-stats-api

**Ships as:** `feat(api)`. Proposal pull request `docs(openspec): propose add-stats-api`; code pull request `feat(api): serve honeypot statistics for the website`.

**Dependencies**

- Inbound from `add-honeypot-server` (Lanius): the metric and log names in its design are the contract. Strix's queries are written against them.
- Inbound from Kubernetes-FLUX `add-minecraft-honeypot`, task 1.3 (synthetic OTLP check): before the LogQL constants in group 4 are merged, the Loki line shape and the stream labels must be confirmed on the live cluster. If they differ from `design.md`, update the LogQL constants and their golden tests in this change before the code pull request is opened.
- Outbound to Kubernetes-FLUX: the release 0.1.0 and the published image (`harbor.onelitefeather.dev/onelitefeather/strix`) are prerequisites for the Flux code pull request. The release is done in Kubernetes-FLUX group 2 after this code pull request is merged.
- Outbound to Launchpad (`add-threat-landscape-page`): the response contract in `design.md` is what the website reads.
- The code pull request contains no file under `openspec/`. Checkboxes are ticked in a follow-up pull request.

## 0. Proposal and repository setup

- [ ] 0.1 (manual) Open the pull request `chore(openspec): initialise openspec` from branch `chore/openspec-init`. It contains `openspec/config.yaml`, `openspec/specs/.gitkeep`, `openspec/changes/archive/.gitkeep` and `.gitignore`. Merge it. Verification: `openspec/config.yaml` on `main` declares `schema: spec-driven`.
- [ ] 0.2 (manual) Open the proposal pull request `docs(openspec): propose add-stats-api` from branch `docs/openspec-propose`. It contains only `openspec/changes/add-stats-api/`. Merge it before group 2 starts. Verification: `openspec validate add-stats-api --strict` passes on `main`.
- [ ] 0.3 Open the bootstrap pull request `ci(release): bootstrap go ci, release-please and renovate`. It adds `go.mod` (module `github.com/OneLiteFeatherNET/strix`, Go 1.26 as in grus), `.github/workflows/go.yml` (copied from grus: gofmt, vet, test, build), `.github/workflows/pr-lint.yml`, `.github/workflows/release-please.yml`, `release-please-config.json` (release-type `simple`, changelog sections as in grus), `.release-please-manifest.json` with `"." : "0.0.0"`, `commitlint.config.mjs` and `renovate.json`. Verification: the `go` and `pr-lint` checks pass.
- [ ] 0.4 (manual) Repository settings: branch protection on `main` requiring the `go` and `pr-lint` checks, and the Harbor push secrets used by the other repositories. Verification: a test pull request without the checks cannot merge.

## 1. Configuration (red, green)

- [ ] 1.1 Red: table-driven test of the configuration read from an injected lookup function (not the process environment): `STRIX_LISTEN` defaults to `:8080`, `STRIX_JOB` defaults to `lanius`, `STRIX_MIMIR_URL` and `STRIX_LOKI_URL` are required, a URL without scheme or host is rejected, `STRIX_ALLOWED_ORIGINS` is split on commas and trimmed, an origin with a path is rejected. Each error names the variable.
- [ ] 1.2 Green: the `config` package.

## 2. Clock, cache and singleflight (red, green)

All tests inject a fake clock and use channels to control the fake backend. No test sleeps.

- [ ] 2.1 Red: a fresh entry is served without a backend call; an entry older than five minutes (clock advanced in the test) triggers exactly one fetch.
- [ ] 2.2 Red: concurrent requests for the same range while a fetch is in flight produce exactly one backend fetch and all receive its result (the fake backend blocks on a channel that the test releases).
- [ ] 2.3 Red: a failed fetch serves the last good value with its original `generatedAt`; with no last good value it reports an error.
- [ ] 2.4 Red: after a failed fetch, no new fetch starts within 30 seconds of the clock; after 30 seconds it starts again.
- [ ] 2.5 Red: entries for `24h`, `7d` and `30d` are independent.
- [ ] 2.6 Green: the cache with an injected clock, a singleflight collapse built on `sync.Mutex` and a channel (standard library only), and the failure backoff.

## 3. Mimir and Loki clients (red, green)

- [ ] 3.1 Red: the Prometheus client sends `GET {base}/api/v1/query` (instant) and `GET {base}/api/v1/query_range` (range) with the query text unchanged, and decodes `vector`, `matrix` and empty results. Tested against an `httptest.Server`.
- [ ] 3.2 Red: the Prometheus client maps an HTTP 500, a response with `"status":"error"`, and invalid JSON to typed errors, and a cancelled context to a cancellation error.
- [ ] 3.3 Green: the Prometheus client, standard library only, with a request context per figure.
- [ ] 3.4 Red: the Loki client sends `GET {base}/loki/api/v1/query` with `query` and `time`, decodes `data.result` streams and the scalar that a metric query returns, and maps errors as in 3.2.
- [ ] 3.5 Green: the Loki client.

## 4. Query builder and response assembly (red, green)

- [ ] 4.1 Red: golden tests of every PromQL and LogQL string for the three ranges (`24h`, `7d`, `30d`), with the job name from configuration. The golden strings are those in `design.md`, decision 2.
- [ ] 4.2 Green: the query builder as pure functions.
- [ ] 4.3 Red: the response mapper, fed with fixture results, produces integers rounded from floats, top lists of at most 10 entries sorted by count descending with ties by key ascending, `topCountries` without `unknown`, `series.step` of `1h`, `6h` and `1d` for the three ranges, and `uniqueSources` set to `null` for `30d` and when the Loki call fails while the other figures succeed.
- [ ] 4.4 Green: the mapper.
- [ ] 4.5 Red: a schema test serialises a response and compares the set of JSON keys with the contract's keys exactly, so that no field outside the contract (no IP address, username, text or ASN) can appear.
- [ ] 4.6 Green: the response types with explicit JSON tags.
- [ ] 4.7 Verification in the live check (not a unit test): the LogQL constants of 4.1 match the Loki line shape found by the synthetic check. Record the result in the code pull request.

## 5. HTTP API (red, green)

- [ ] 5.1 Red: `GET /v1/stats` without a range returns `200` with `range` `7d`; `range=24h` and `range=30d` return their steps; `range=1y`, an empty value and `range=7d&range=24h` return `400` with a JSON error body.
- [ ] 5.2 Red: successful responses carry `Content-Type: application/json; charset=utf-8`, `Cache-Control: public, max-age=300`, and `Vary: Origin`; error responses carry `Cache-Control: no-store`.
- [ ] 5.3 Red: an origin in `STRIX_ALLOWED_ORIGINS` gets `Access-Control-Allow-Origin` with that origin; an origin not in the list gets no CORS header but still gets the document; `POST`, `PUT` and `OPTIONS` return `405` with `Allow: GET, HEAD`; `HEAD` returns the headers only.
- [ ] 5.4 Red: when no last good value exists and the backend fails, the response is `503` with the JSON error body and `Cache-Control: no-store`.
- [ ] 5.5 Red: `GET /healthz` returns `200`; `GET /readyz` returns `503` before the configuration and the handler are wired and `200` afterwards; neither is exposed by the public Ingress (checked in Kubernetes-FLUX).
- [ ] 5.6 Green: the handler, the routing with `net/http` patterns, and the header rules.

## 6. Application wiring and shutdown (red, green)

- [ ] 6.1 Red: an end-to-end test wires `httptest` fake Mimir and Loki servers that serve the fixture data in `testdata/`, sends `GET /v1/stats?range=7d` and compares the body with a golden file.
- [ ] 6.2 Red: a termination signal (sent through the context, not the OS) stops the server, lets an in-flight request finish, and returns within the ten-second limit.
- [ ] 6.3 Green: `cmd/strix/main.go` with `log/slog` JSON logging and no client address in any log line (a test asserts that a request from a known address leaves no trace of the address in the captured log).

## 7. Image and pipelines

- [ ] 7.1 Dockerfile: multi-stage build with `golang:1.26.11-alpine`, `CGO_ENABLED=0`, `-trimpath`, runtime `gcr.io/distroless/static-debian12:nonroot`, user `65532:65532`, `ENTRYPOINT ["/strix"]`. Verification: `docker build` succeeds, and `docker run --read-only` with the three required variables serves `/healthz`.
- [ ] 7.2 CI: `go.yml` runs gofmt, `go vet ./...`, `go test ./...` and `go build ./cmd/...` on pull requests and on `main`. Verification: the check is green on the code pull request.
- [ ] 7.3 Image publishing: a `prototype-images` workflow (manual dispatch, tag `prototype-<sha>`) and a release job (version tag on a release) publish `onelitefeather/strix` through the same reusable docker-publish workflow as grus. Verification: the image is pushed and the signing step succeeds.

## 8. Open the code pull request

- [ ] 8.1 Open the code pull request from a branch of `main` with the title `feat(api): serve honeypot statistics for the website`. The description follows the repository's pull request template, in English, with the golden query strings reviewed against the live check from task 4.7 and the test results. It contains no file under `openspec/` and no session attribution line. Verification: `go` and `pr-lint` are green, and `git diff --name-only main` shows no path starting with `openspec/`.
