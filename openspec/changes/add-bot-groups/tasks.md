# Tasks: add-bot-groups

**Ships as:** `feat(api)`. Proposal pull request `docs(openspec): propose add-bot-groups`; code pull request `feat(api): add the bot groups endpoint`.

**Test runs:** unit tests run with `go test ./...` and need no database. Store tests that need PostgreSQL carry the build tag `integration` and run through Testcontainers, locally through the slot runner: `heavy go test -tags integration -p 1 ./...`.

**Dependencies**

- Inbound from `add-stats-api`: the `bots`, `sessions` and `suppressed_ips` tables, the cache and single-flight code, the error body and the CORS handling. This change extends them and does not change their behaviour.
- Outbound to Kubernetes-FLUX: after the Strix release that contains this change, a separate Flux pull request routes the path prefix `/v1/groups` through the Cloudflare Tunnel Ingress (prefix paths only). It is not a task of this change and is not part of the code pull request.
- Outbound to the website (`add-threat-landscape-page`, Launchpad): reads `GET /v1/groups` and links to `GET /v1/bots?asn=`. The contract in `design.md` is what it relies on.
- The code pull request contains no file under `openspec/`. Checkboxes are ticked in a follow-up pull request.

## 0. Proposal and open questions

- [ ] 0.1 (manual) Open the proposal pull request `docs(openspec): propose add-bot-groups` from branch `docs/propose-add-bot-groups`. It contains only `openspec/changes/add-bot-groups/`. Merge it before group 1 starts. Verification: `openspec validate add-bot-groups --strict` passes on `main`.
- [ ] 0.2 (manual) Settle open questions 1 and 2 in `design.md` with the maintainer: the numeric response-time target and whether the website needs `asOrg` for `by=country`. Verification: the answers are written into `design.md` in the proposal pull request, before the code pull request is opened.

## 1. Store: grouping (red)

Store tests that need PostgreSQL are integration tests (tag `integration`). Each test creates its own schema and fixtures; no test depends on another's rows or order.

- [ ] 1.1 Red: `by=asn` groups bot rows by ASN and reports `bots`, the sum of `sessions`, the minimum `first_seen`, the maximum `last_seen` and the maximum `max_stage` per group.
- [ ] 1.2 Red: bot rows without an ASN form one group with key `unknown` and a `null` ASN; the same holds for `by=country` with a `null` country.
- [ ] 1.3 Red: a suppressed address is not counted in any field of its group; a group whose only bot is suppressed is absent.
- [ ] 1.4 Red: `asOrg` is the `as_org` of the bot with the most recent `last_seen` among those with a non-NULL `as_org`, and `null` when none has one.
- [ ] 1.5 Red: for each of `bots`, `sessions` and `last_seen`, groups with equal sort values come in ascending key order, compared as text (ASN `10` before `2`).
- [ ] 1.6 Red: `ListBots` with an ASN filter returns only bots of that ASN; a bot without an ASN never matches; the filter combines with `stage` as an AND.
- [ ] 1.7 Red: `ListBots` with `protocol` returns a bot that has at least one session with that version, also when the bot has sessions with other versions; a bot with only other versions is absent.
- [ ] 1.8 Red: `ListBots` with `brand` matches the lower-cased session brand; `username` matches case-insensitively and only exactly (`adm` does not match `admin`); `server` matches case-insensitively; each of the four filters is evaluated over sessions independently.
- [ ] 1.9 Red: ingestion stores the protocol version as a decimal string for the Lanius fixture values, as the telemetry contract states, so that the `protocol` filter matches what ingestion wrote (the check of `design.md`, "Protocol storage").
- [ ] 1.10 Red: `by=protocol` counts a bot once for each version it used (a bot with versions 763 and 767 is in both groups); `sessions` counts only sessions of that version; `bots`, `firstSeen`, `lastSeen` and `maxStage` are computed over the bots with such a session; sessions without a version form the `unknown` group with `protocolVersion` `null`.
- [ ] 1.11 Red: for `by=asn` and `by=country`, the item's `protocolVersion` is `null`.

## 2. Store: grouping and ASN filter (green)

- [ ] 2.1 Green: the `Store` interface gains a group method taking the grouping key, the sort key and the limit, with one parameterized statement in `internal/store/postgres`, `visible` rows without suppressed addresses, the fixed sort columns from Go and the `unknown` bucket. Verification: tests 1.1 to 1.5 pass.
- [ ] 2.2 Green: `BotFilter` gains an optional ASN field and the query adds `b.asn = $n` only when it is set. Verification: test 1.6 passes and the existing bot-list tests are unchanged.
- [ ] 2.3 Green: the `protocol`, `brand`, `username` and `server` filters as parameterized `EXISTS` subqueries over `sessions`, one per filter, added only when set; the `by=protocol` statement described in `design.md`. Verification: tests 1.7 to 1.11 pass.

## 3. HTTP validation (red, green)

Unit tests use a fake store that counts its calls and records its arguments. No test reads the process environment or the network.

- [ ] 3.1 Red: `/v1/groups` answers 400 with a JSON error body and makes no store call for: a missing `by`, `by=org`, `sort=name`, `limit=0`, `limit=101`, `limit=abc`, and a repeated `by`, `sort` or `limit`.
- [ ] 3.2 Red: `/v1/groups` without `sort` and `limit` passes `sort=bots` and `limit=50` to the store.
- [ ] 3.3 Red: `/v1/bots` answers 400 for `asn=0`, `asn=-1`, `asn=AS64500` and a repeated `asn`; `asn=64500` passes the value to the store filter.
- [ ] 3.4 Red: `/v1/groups?by=protocol` is accepted; `by=PROTOCOL` and `by=protocol&by=asn` answer 400.
- [ ] 3.5 Red: `/v1/bots` answers 400 for `protocol=100001`, `protocol=-2`, `protocol=76a`, `brand` of 33 characters, `brand` with a character outside `A-Za-z0-9._-`, `username` of 17 characters or with `-`, `server` with a space or a control character or 256 characters, and a repeated `protocol`, `brand`, `username` or `server`; each accepted boundary value (`protocol=-1`, `protocol=100000`, `brand=Vanilla` reaching the store as `vanilla`, 32-character brand, 16-character username, 255-character server) reaches the store.
- [ ] 3.6 Green: the query validation for groups and the ASN parameter in the `api` package, using the same error body as the other endpoints. Verification: tests 3.1 to 3.5 pass.

## 4. HTTP headers, cache and privacy (red, green)

All time-dependent tests inject the fake clock. No test sleeps.

- [ ] 4.1 Red: a successful group response carries `Cache-Control: public, max-age=60`; a 400 response carries `Cache-Control: no-store`.
- [ ] 4.2 Red: a request from an allowlisted origin receives `Access-Control-Allow-Origin` for that origin; a request from another origin receives no allow-origin header.
- [ ] 4.3 Red: two requests for the same group key within 60 seconds cause one store call; a request after 60 seconds causes a second call.
- [ ] 4.4 Red: concurrent requests for the same group key while a computation is in flight cause one store call and all receive its result (the fake store blocks on a channel the test releases).
- [ ] 4.5 Red: after a failed computation the last good group result is served with its original `generatedAt`; with no last good result the response is 503.
- [ ] 4.6 Red: a group response has exactly the documented keys for the document and for each item (including `protocolVersion`), and contains no address, username or bot text from the fixture.
- [ ] 4.7 Red: group results and bot-view results share the 256-key bound; the least recently used key is evicted.
- [ ] 4.8 Green: the handler for `/v1/groups`, the cache key from the validated parameters, the JSON view with the documented field names and `null` for absent values. Verification: tests 4.1 to 4.7 pass; `go test ./...` and `gofmt -l` are clean.

## 5. Query plans and the index decision

- [ ] 5.1 Seed a PostgreSQL database with 365 days of bot rows and sessions at the expected size and run `EXPLAIN (ANALYZE, BUFFERS)` for the group query with `by=asn`, `by=country` and `by=protocol`, for `/v1/bots?asn=` and for `/v1/bots` with each of `protocol`, `brand`, `username` and `server`. Run through `heavy` so that the machine stays bounded. Record the plans and timings in the code pull request description. Verification: the timings meet the target settled in task 0.2.
- [ ] 5.2 (conditional) Only if task 5.1 misses the target: red, then green, a migration `0002_bot_groups.sql` adding `bots_asn_idx ON bots (asn, last_seen DESC, ip DESC)` and `bots_country_idx ON bots (country)`, with a migration test that the indexes exist after `migrate`. Re-run task 5.1 and record the new plans. Verification: target met; no existing row changes.

## 6. Open the code pull request

- [ ] 6.1 Open the code pull request from a branch of `main` with the title `feat(api): add the bot groups endpoint`. The description follows the repository's pull request template, in English. It describes the problem for the website reader: which networks and countries the bots come from, and how a group is opened. It lists the response contract, the test results and the plans of task 5.1, and contains no session attribution line. It contains no file under `openspec/`. Verification: `go`, `go-integration` and `pr-lint` are green, and `git diff --name-only main` shows no path starting with `openspec/`.
