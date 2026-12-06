## Context

The firewall fw01 (OPNsense) in front of the honeypot has a pf pass rule with `max-src-conn 30, max-src-conn-rate 15/60, overload <lanius_abuse> flush global`, and a rule `block in quick from lanius_abuse`. The table `lanius_abuse` is an OPNsense alias of type External. A source that is put into the table is blocked before it reaches Lanius, so it produces no events in Loki and no rows in the `bots` table of Strix, unless it had sessions before it was listed.

Strix already stores one row per address in `bots`, sessions in `sessions`, the suppression list in `suppressed_ips`, and it runs a single ingester that holds a PostgreSQL advisory lock (`internal/store/postgres/leader.go`). The public API has no metrics endpoint yet; `/healthz` and `/readyz` are the only operator endpoints.

### Verified facts

Checked on 2026-12-06 in the OPNsense core source on the `master` branch and in the OPNsense documentation (Context7 `/opnsense/docs`). **Not verified against the live fw01**; the open questions name what the live check must confirm.

- Endpoint: `GET https://<fw01>/api/firewall/alias_util/list/<alias>`. `AliasUtilController::listAction($alias)` runs the backend action `filter list table` with the alias name. That runs `list_table.py`, which executes `pfctl -t <alias> -vT show` and returns `{"items": [...]}`, one item per table entry: `{"ip": "<address>", ...}`. Entries carry packet and byte counters with pf-derived key names only when traffic was seen; Strix does not read them.
- The controller returns the result through `searchRecordsetBase`, which produces the OPNsense search shape: `{"total": N, "rowCount": N, "current": 1, "rows": [{"ip": "..."}]}`. The paging parameters (`current`, `rowCount`, `searchPhrase`) are read from the request. The design sends `rowCount=-1`; whether that returns all rows is part of the live check.
- Authentication: HTTP Basic with the API key as user name and the API secret as password. The key belongs to an OPNsense user whose effective privileges must include the endpoint (OPNsense API documentation, "Use the API").
- The alias must exist; an unknown alias is an error for the poller.
- Strix never calls a POST endpoint of the alias API.

Other facts: Mimir is at `mimir-gateway.grafana.svc.cluster.local`, multitenancy off (`add-stats-api`). Lanius counter and attribute names are taken from `measure-connection-traffic`.

## Goals / Non-Goals

**Goals**

- Each rate-limited source has a history: when it first entered the table, when it was last seen in it, and when it left.
- Bot views and `/v1/stats` show the current rate-limit state, the traffic of each bot and the traffic totals and peak of the range.
- A failed poll, a missing secret or an unreachable firewall never breaks an API response and never ends an open history entry.
- The feature is off unless configured, and it adds no third-party dependency.

**Non-Goals**

- Writing to fw01, changing rules or limits, or removing entries from the table.
- Exact traffic accounting or per-address traffic in Mimir.
- Listing sources that never reached Lanius as bots (open question 5).
- Authentication of the public endpoints.

## Decisions

### 1. Source of the rate-limited sources: poll the alias

Options:

1. **Poll the OPNsense alias API every 60 seconds.** Chosen. The table is the single source of truth, the API is read-only for us, and the membership is exactly what pf enforces.
2. **Read the firewall log.** Rejected: fw01 would have to ship logs to Loki or Strix, a second pipeline for one table, and the log says when a block happened, not whether the entry still exists.
3. **Let fw01 push changes** (a script on entry and exit). Rejected: needs a script on the firewall that the operator maintains, and a missed push creates a wrong history without a way to detect it. The poll is self-correcting on the next run.

Decision: option 1. The poll interval is 60 seconds, so the history is accurate to about one minute.

### 2. History model: one row per stay in the table

Table `rate_limit_history`: `ip`, `first_seen` (the poll time of the first poll that saw this entry), `last_seen` (the poll time of the latest poll that saw it), `left_at` (the poll time of the first poll that did not see it; `NULL` while the entry is in the table). A new entry after `left_at` is a new row, so the table keeps the full history. A partial unique index on `ip WHERE left_at IS NULL` guarantees at most one open stay per address.

- `rateLimitedSince` is the `first_seen` of the open row.
- Each successful poll runs one transaction: insert rows for addresses that are in the table and have no open row; update `last_seen` for addresses that are in the table and have an open row; set `left_at` for open rows whose address is not in the table.
- A failed poll (HTTP error, timeout, parse error, unknown alias) changes nothing. Only a successful response closes entries. An empty successful response does close all open entries, because pf reports an empty table as empty.
- Entries that are not single host addresses (networks) are skipped and counted in a log line, because overload only adds hosts.

Precision: entry and exit times are poll times, so they carry an error of up to one poll interval.

### 3. Leader only, no extra lock

The poller runs inside the ingester's leader loop (the advisory lock of `leader.go`). When the lock is lost, polling stops; the next leader's first successful poll reconciles the history. Because a failed poll closes nothing, a leader change does not create false exits.

### 4. Traffic: per session, totals on the bot

- `sessions` gets nullable columns `bytes_in` and `bytes_out`, filled from the `disconnect` record. A session without a disconnect record keeps `NULL`.
- `bots` gets nullable `bytes_in` and `bytes_out`. A session's bytes are added to its bot once, when the session's bytes change from `NULL` to a value. A replayed batch therefore does not count twice. `NULL` on the bot means that no session of the bot has a measured value.
- Retention and suppression subtract the bytes of the sessions they delete, in the same transaction as the deletion, so that the bot totals always equal the sums over its retained sessions.
- Range totals (`totals.bytesIn`, `totals.bytesOut`) are sums over sessions that started within the range, not suppressed, and have a value. `NULL` when no session in the range has a value.
- An index `sessions_started_at_idx ON sessions (started_at)` serves the range sums.

### 5. Metric: hand-written Prometheus text

The metric is served at `GET /metrics` on the internal listener. The Ingress route does not publish it. The format is Prometheus text, written by hand for a few series. Alternative: `prometheus/client_golang`. Rejected for now: the project keeps third-party dependencies to those a proposal justifies, and three counters and gauges do not justify one. Series:

- `strix_opnsense_polls_total{result="ok"|"error"}`
- `strix_opnsense_last_success_timestamp_seconds`
- `strix_rate_limited_sources` (open stays, excluding suppressed addresses)

### 6. Configuration: disabled unless the URL is set

- `STRIX_OPNSENSE_URL`: base URL of fw01, for example `https://fw01.<internal>`. Unset means the feature is disabled and the rate-limit fields report `false`, `null` and `0`.
- `STRIX_OPNSENSE_API_KEY`, `STRIX_OPNSENSE_API_SECRET`: from a Kubernetes Secret through `secretKeyRef`. When the URL is set and one of them is missing, Strix refuses to start, so that a missing credential is not mistaken for "disabled".
- `STRIX_OPNSENSE_CA_FILE`: PEM file with the CA of fw01, mounted from a Secret or ConfigMap. Empty means the system trust store.
- `STRIX_OPNSENSE_INSECURE_SKIP_VERIFY`: `false` by default. `true` is accepted for a self-signed certificate that cannot be given a CA; Strix logs a warning at startup.
- `STRIX_OPNSENSE_ALIAS`: default `lanius_abuse`.
- `STRIX_OPNSENSE_POLL_INTERVAL`: default `60s`, not below `10s`.
- `STRIX_LINK_CAPACITY_BPS`: default `1000000000`, the value of `linkCapacityBitsPerSecond`.

Secrets and the URL with any userinfo are never logged. Errors name the alias and the HTTP status, not the request.

### 7. Peak bit rate from Mimir

The PromQL query is the one given in the requirement, with the range of the request:

`max_over_time(sum(rate(lanius_bytes_total[5m]))[<range>:5m]) * 8`

It is evaluated as an instant query at the time of the request, with `<range>` set to `24h`, `7d` or `30d`. The result is bits per second, rounded to the nearest integer. `null` when Mimir returns no sample, so that "not measured" is not shown as "no traffic". Verification status: **not verified** against the live Mimir; the check is a task. The query sums both directions, so it is the sum of inbound and outbound traffic; open question 6 asks whether the saturation comparison should use each direction.

The stats cache (5 minutes per range, `add-stats-api`) applies to the peak too.

### 8. API contract

Bot items (`GET /v1/bots`) and detail (`GET /v1/bots/{ip}`):

- `rateLimited`: boolean, `true` when the address has an open stay.
- `rateLimitedSince`: the timestamp of `first_seen` in the format of `firstSeen`, or `null`.
- `bytesIn`, `bytesOut`: integers, bytes of all retained sessions of the bot; `null` when no session has a value.

Session items (detail): `bytesIn`, `bytesOut`, integers or `null`.

Filter: `GET /v1/bots?rate_limited=true` returns only bots with an open stay. The only accepted value is `true`; any other value and a repeated parameter answer 400 with the error body of the other endpoints. The filter combines with the other filters as an AND.

Stats (`GET /v1/stats`):

- `totals.bytesIn`, `totals.bytesOut`: integers as in decision 4, or `null`.
- `rateLimitedSources`: integer, the number of open stays excluding suppressed addresses.
- `peakBitsPerSecond`: integer or `null` (decision 7).
- `linkCapacityBitsPerSecond`: integer from configuration.
- `trafficBasis`: the string `payload-estimate`. It states in the document itself that the traffic figures are payload bytes, not wire bytes.

Freshness: rate-limit state is up to one poll interval old, plus up to 60 seconds of cache for bot views. The response does not carry a separate timestamp for the last successful poll; the metric carries it.

## Backend queries

| Query | Where | Verified against a live backend |
|---|---|---|
| `GET /api/firewall/alias_util/list/lanius_abuse?rowCount=-1` with Basic auth | OPNsense fw01 | No. Endpoint and response shape verified in OPNsense core source and documentation. Live check: task 10.1. |
| `max_over_time(sum(rate(lanius_bytes_total[5m]))[<range>:5m]) * 8` | Mimir, instant query | No. Live check: task 10.3. |
| `INSERT`/`UPDATE` of `rate_limit_history` in one transaction per poll | PostgreSQL | No. Tested against PostgreSQL through Testcontainers (tasks 4 and 5). |
| `SUM(bytes_in)`/`SUM(bytes_out)` over `sessions` by `started_at` | PostgreSQL | No. Plan check against the seeded database in task 5.10. |
| Loki | none added | Not applicable. Lanius's `disconnect` attribute names are provisional until `measure-connection-traffic` is deployed. |

## Consequences

- Positive: the honeypot's view of blocked bots becomes visible, with a history, without changing the firewall.
- Positive: the poll is read-only and a failed poll cannot damage the history.
- Positive: traffic fields are nullable, so the change is correct before Lanius sends bytes.
- Negative: the poll needs a privileged-looking API key on the Strix side and a network path from the `lanius` namespace to fw01.
- Negative: the history holds more addresses than the `bots` table (sources that never reached Lanius), so the stats and the bot list can disagree on the count of bots (open question 5).
- Negative: the traffic figures are an estimate and are labelled as such in the response (`trafficBasis`).

## Open questions

1. **Network reachability of the fw01 API from the `lanius` namespace.** The Strix pod needs an egress NetworkPolicy to the address and port of the fw01 API (the web GUI port, 443 unless the operator changed it), reached from the cluster network. Check whether the cluster's default-deny egress applies to the namespace and which interface routes to fw01. Owner: Kubernetes-FLUX.
2. **Creation of the OPNsense API user with minimal privileges (manual operator step).** Create a user that only reads the alias. Open point: OPNsense grants API access per page or per privilege, so a privilege that covers `alias_util/list` may also cover the POST endpoints that change the alias. The live check must show which privilege is needed and whether the key can still add, delete or flush entries. If it can, the risk is documented and the key is stored only in the Secret. The operator performs this step; Strix never creates users.
3. **Paging.** Confirm on fw01 that `rowCount=-1` returns every row. If it does not, the poller pages with `current` and `rowCount` until `rows` is complete.
4. **Filter reload clears the table.** If an OPNsense filter reload or an alias change empties the pf table, every open stay ends and reappears one poll later, which creates a short false stay and resets `rateLimitedSince`. Measure this on fw01 before the code pull request. If it happens, the design needs a rule such as "an exit counts only after two consecutive polls without the entry".
5. **Rate-limited sources without a bot row.** A source may enter the table before it has any session in Lanius, so it has no `bots` row, no ASN and no country. Options: (a) count it in `rateLimitedSources` only, as proposed; (b) create a bot row with zero sessions. (b) would invent a profile with no data, so (a) is proposed. The maintainer confirms (a). The website then cannot list such a source.
6. **Peak per direction.** The query given in the requirement sums inbound and outbound bytes. A full-duplex 1 Gbit/s link has capacity per direction, so the comparison with `linkCapacityBitsPerSecond` might use the larger of the two directions instead (`max(sum by (direction)(...))`). Decide with the maintainer before the stats are shown as saturation.
7. **Open sessions.** A session whose disconnect record never arrives (Lanius restart) has no bytes and counts as zero in the totals. Confirm that the undercount is acceptable for the website's estimate.
8. **Privacy notice.** The history publishes nothing new, but it stores addresses of blocked sources. The legitimate-interest assessment (`add-stats-api`) must cover rate-limited sources as well; update the privacy notice text before the code pull request.
