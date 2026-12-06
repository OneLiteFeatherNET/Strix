## Context

The firewall fw01 (OPNsense) in front of the honeypot has a pf pass rule with `max-src-conn 30, max-src-conn-rate 15/60, overload <lanius_abuse> flush global`, and a rule `block in quick from lanius_abuse`. The table `lanius_abuse` is the target of pf's overload. A source that is put into the table is blocked before it reaches Lanius, so it produces no events in Loki and no rows in the `bots` table of Strix, unless it had sessions before it was listed. pf never removes an entry on its own, so today a source stays blocked permanently.

Strix already stores one row per address in `bots`, sessions in `sessions`, the suppression list in `suppressed_ips`, and it runs a single ingester that holds a PostgreSQL advisory lock (`internal/store/postgres/leader.go`). The public API has no metrics endpoint yet; `/healthz` and `/readyz` are the only operator endpoints.

### Verified facts

Checked on 2026-12-06 in the OPNsense core source on the `master` branch (`src/opnsense/mvc/app/controllers/OPNsense/Firewall/Api/AliasUtilController.php`, class `AliasUtilController extends ApiControllerBase`) and in the OPNsense documentation (Context7 `/opnsense/docs`, "Use the API"). **Not verified against the live fw01**; the open questions name what the live check must confirm.

- **List:** `GET https://<fw01>/api/firewall/alias_util/list/<alias>` runs `configdpRun("filter list table", [alias])`, which runs `pfctl -t <alias> -vT show`. The result goes through `searchRecordsetBase`: `{"total": N, "rowCount": N, "current": 1, "rows": [{"ip": "..."}]}`. Paging parameters are read from the request; the design sends `rowCount=-1`. Whether that returns every row is open question 3.
- **Delete:** `POST https://<fw01>/api/firewall/alias_util/delete/<alias>` with the form field `address=<ip>`. The code reads it with `$this->request->getPost("address")` after checking `isPost()` and `hasPost("address")`; **a JSON body is not read**, so the request is form-encoded. For an alias of type `host` or `network` the address is also removed from the saved configuration; for other types (`lanius_abuse` is a pf overload target, not necessarily a configured alias) only the live table entry is removed by `configdpRun("filter delete table", [alias, address])`. Success returns `{"status": "done"}`; a missing POST or field returns `{"status": "failed"}`. **The delete action does not validate the address format**, so Strix validates every address as `netip.Addr` before sending it.
- **Add:** `POST /api/firewall/alias_util/add/<alias>` with `address`. It validates the address against `[^0-9a-f:./_]` and returns `not_an_address` on a mismatch; `failed` with `nonexistent alias` for an unknown alias. Used by the re-add of active bans (decision 4) and by `strix ban` (decision 6).
- **Flush:** `POST /api/firewall/alias_util/flush/<alias>` empties the table. Strix never calls it.
- **Authentication:** HTTP Basic with the API key as user name and the API secret as password. The docs state that the owner of the key must have the endpoint in its "Effective Privileges", and that the privileges are the page-level ACLs, which are checked per URL pattern.
- **Privilege:** the ACL pattern that covers `/api/firewall/alias_util/*` could not be read from the source tree in this check (the ACL location was not at the paths tried). Open question 2 requires reading the privilege that covers it on fw01 (System ▸ Access ▸ Users, effective privileges) before the code pull request.
- The alias must exist in the table namespace; an unknown alias is an error for list and add. Whether `lanius_abuse` appears in OPNsense's alias model at all is part of the live check.

Other facts: Mimir is at `mimir-gateway.grafana.svc.cluster.local`, multitenancy off (`add-stats-api`). Lanius counter and attribute names are taken from `measure-connection-traffic`.

## Goals / Non-Goals

**Goals**

- Every offense of a rate-limited source is recorded once, with its time and its ban length; the ban length grows with the number of offenses in a 30-day window.
- Expired bans are removed from the firewall table, and the database decides; the public API reads the database only.
- Active bans are re-added when a filter reload has cleared the table, so bans survive a reload.
- A failed firewall call never breaks an API response, never releases a ban early, and never opens a false offense.
- Bot views and `/v1/stats` show the ban state, the offense count, the traffic of each bot and the traffic totals and peak of the range.
- The feature is off unless configured, and it adds no third-party dependency.

**Non-Goals**

- Detection outside pf, rule or limit changes, flushing the table, or writes to any alias other than `lanius_abuse`.
- Exact traffic accounting or per-address traffic in Mimir.
- Listing sources that never reached Lanius as bots (open question 5).
- Authentication of the public endpoints, and any public ban or unban endpoint.

## Decisions

### 1. Detection stays in pf; Strix polls the alias

Options:

1. **Poll the alias list every 60 seconds.** Chosen. The table is the single detection point, pf already enforces the limit, and the poll is read-only.
2. **Read the firewall log.** Rejected: a second pipeline from fw01 into Loki or Strix for one table, and a log says when a block happened, not whether it still applies.
3. **Let fw01 push entries.** Rejected: needs a script on the firewall, and a missed push creates a wrong history without a way to detect it.

Decision: option 1. Detection is accurate to about one poll interval (60 seconds).

### 2. Where the ban logic runs: Strix, not an OPNsense cron job

Options:

1. **A cron job or script on fw01** that reads the table, tracks offenses and runs `pfctl -T delete` after the ban. Rejected: hand-written shell or PHP on the firewall that the operator maintains, not Git-managed or tested, its history would live in a file on fw01, and a lost file loses the offense counts.
2. **pf-native expiry** (`pfctl -t lanius_abuse -T expire <seconds>`). Rejected: one fixed duration for every entry, so no escalation, no history, and the duration would be a global setting of the firewall.
3. **A Strix reconciler inside the ingester, using the OPNsense API.** Chosen. The logic is Go code in the repository, covered by F.I.R.S.T. tests, its history is in PostgreSQL with the rest of the bot data, and fw01 gets no new script. Strix only ever uses the list, add and delete actions of one alias (decision 5).

Decision: option 3. Consequence: the ban state depends on PostgreSQL and on the API key; if either is missing, nothing is removed, and the ban lasts longer.

### 3. Offenses, escalation and the lookback window

Table `rate_limit_offenses`: `id`, `ip`, `detected_at` (the poll time of the poll that first saw the address without an active ban), `offense_number` (1-based, within the lookback window at detection), `ban_until` (`detected_at` plus the duration of `offense_number`), `released_at` (`NULL` while the ban is open), `released_by` (`expiry` or `manual`). A partial unique index on `ip WHERE released_at IS NULL` allows at most one open offense per address.

Schedule (environment, defaults): `STRIX_BAN_SCHEDULE=1h,6h,24h,168h,720h` and `STRIX_BAN_LOOKBACK=720h`. The durations use Go syntax, so 7 days is `168h` and 30 days is `720h`. Offense number `n` gets the `n`-th duration, and every number above the list length gets the last one.

- `offense_number` = 1 + the number of offense rows of the address with `detected_at` within the lookback window before the detection.
- A clean address starts again at 1 hour once the lookback window has passed without an offense. This is a count of rows, so a clean address needs no reset job.
- Retention: offense rows whose `COALESCE(released_at, ban_until)` is older than 365 days are deleted in the daily sweep, together with the bytes of decision 7.

### 4. The reconciliation cycle (leader only, every 60 seconds)

The reconciler runs inside the ingester's leader loop (the advisory lock of `leader.go`). One cycle:

1. **Poll.** `ListAlias` returns the set `T` of single host addresses (networks are skipped and counted in a log line). A failed poll (HTTP error, timeout, unknown alias, unparsable response, missing `rows`) ends the cycle: nothing is opened, released or removed, and the failure is counted. An empty successful response is a real empty table.
2. **New offenses.** For each address in `T` that has no open offense row, insert an offense row (decision 3). Suppression does not affect this step (decision 4 rationale below).
3. **Expiry.** For each open offense row with `ban_until <= now`:
   - if the address is still in `T`, call `POST .../delete/<alias>` with `address`; on `status: done`, set `released_at` and `released_by = expiry`; on any other result, keep the row open and count the failure (the address stays blocked: fail closed);
   - if the address is not in `T` (already gone, for example after a filter reload), set `released_at` without a call.
4. **Enforcement.** An open row with `ban_until > now` whose address is not in `T` (a filter reload or an alias change cleared it) is re-added: `POST .../add/<alias>` with `address`. On `status: done` the re-add is counted in `strix_opnsense_readds_total{result="ok"}`; otherwise it is counted with `result="error"`, logged, and retried in the next cycle. The gauge `strix_rate_limit_bans_not_enforced` is the number of active bans still not in the table after the cycle, including those whose re-add failed.

**Rollout.** The first successful poll of a deployed reconciler sees every address that is already in the table, with no open offense row, and records each as offense 1 detected at that first sight (the lookback count is 0). This is the same rule as step 2, so no special case is needed; the test covers it.

**Suppression.** A suppressed address is still a pf entry, and a ban that is active is still enforced by pf. Suppression therefore does not stop the ban mechanics: it does not stop offense rows, expiry or removal, and it does not delete rows. It hides the address from the public views and from the counts (`rateLimitedSources`, `rateLimitedSince` and the `rate_limited` filter). This replaces the earlier rule that suppression deletes the history; deleting an open row would make the next poll record the address as a new offense 1.

### 5. Key scope and fail-closed behaviour

- The OPNsense key is used for three actions only: `GET .../list/<alias>`, `POST .../add/<alias>` and `POST .../delete/<alias>`, all for the alias `lanius_abuse` (configured with `STRIX_OPNSENSE_ALIAS`). The client has no other method: `flush` is never called, and no other alias is touched. The key scope is list, add and delete, as decided by the maintainer.
- The alias utility's privilege cannot yet be shown to be limited to one alias (open question 2). If the live check finds that the key can also change other aliases, that is documented as a risk in the code pull request and the key lives only in the Secret.
- **Fail closed:** when a removal or a re-add fails, or the API is unreachable, the address keeps its last state: a failed removal leaves it listed, so the ban lasts longer; a failed re-add leaves it unlisted until the next cycle. The failure is logged with the alias and the HTTP status, never with the secret or the full URL, and counted in `strix_opnsense_removals_total{result="error"}`, `strix_opnsense_readds_total{result="error"}` or `strix_opnsense_polls_total{result="error"}`.
- **Network:** the only destination is `https://10.200.2.1:443`. Flux allows exactly this egress from the `lanius` namespace (see Impact).

### 6. Manual overrides

- `strix unban <ip>`: validates the address, calls `POST .../delete/<alias>` (the same call as expiry), and on `status: done` sets `released_at` and `released_by = manual` on the open row. The history stays. If the call fails, the command exits with an error and writes nothing, so the database never says released while the address is still in the table. If no open row exists, the command still removes the table entry and records nothing.
- `strix ban <ip> --duration <d>`: validates the address, calls `POST .../add/<alias>` with `address`, and on `status: done` inserts an offense row with `released_by` `NULL`, `ban_until` `now + d`, and an offense number counted like an automatic one. If the add call fails, the command exits with an error and writes no row, so the database never says banned while pf does not enforce the ban.
- Race: a poll that runs during `unban` may still see the address; the next cycle sees it absent and nothing happens. An address that is unbanned and listed again in the same window is a new offense.

### 7. Traffic: per session, totals on the bot

- `sessions` gets nullable columns `bytes_in` and `bytes_out`, filled from the `disconnect` record. A session without a disconnect record keeps `NULL`.
- `bots` gets nullable `bytes_in` and `bytes_out`. A session's bytes are added to its bot once, when the session's bytes change from `NULL` to a value. A replayed batch therefore does not count twice. `NULL` on the bot means that no session of the bot has a measured value.
- Retention subtracts the bytes of the sessions it deletes, in the same transaction as the deletion, so that the bot totals always equal the sums over its retained sessions. Suppression deletes the bot's sessions and bot row as `add-bot-groups` defines, and the same subtraction rule applies to the bytes; the offense records of decision 4 are kept.
- Range totals (`totals.bytesIn`, `totals.bytesOut`) are sums over sessions that started within the range, not suppressed, and have a value. `NULL` when no session in the range has a value.
- An index `sessions_started_at_idx ON sessions (started_at)` serves the range sums.

### 8. Metric: hand-written Prometheus text

The metric is served at `GET /metrics` on the internal listener only; the Ingress route does not publish it. Format: Prometheus text, written by hand for a few series. Alternative `prometheus/client_golang`: rejected for now, because the project keeps third-party dependencies to those a proposal justifies, and these series do not justify one. Series:

- `strix_opnsense_polls_total{result="ok"|"error"}`
- `strix_opnsense_removals_total{result="ok"|"error"}`
- `strix_opnsense_readds_total{result="ok"|"error"}`
- `strix_opnsense_last_success_timestamp_seconds`
- `strix_rate_limited_sources` (open bans excluding suppressed addresses)
- `strix_rate_limit_bans_not_enforced` (decision 4, step 4)

### 9. Configuration: disabled unless the URL is set

- `STRIX_OPNSENSE_URL`: base URL, exactly `https://10.200.2.1:443` in production. Unset means the feature is disabled and the rate-limit fields report `false`, `null` and `0`. A URL with user information is rejected.
- `STRIX_OPNSENSE_API_KEY`, `STRIX_OPNSENSE_API_SECRET`: from a Kubernetes Secret through `secretKeyRef`. When the URL is set and one of them is missing, Strix refuses to start, so that a missing credential is not mistaken for "disabled".
- `STRIX_OPNSENSE_CA_FILE`: PEM file with the CA of fw01, mounted from a Secret or ConfigMap. Empty means the system trust store.
- `STRIX_OPNSENSE_INSECURE_SKIP_VERIFY`: `false` by default. `true` is accepted for a self-signed certificate that cannot be given a CA; Strix logs a warning at startup.
- `STRIX_OPNSENSE_ALIAS`: default `lanius_abuse`.
- `STRIX_OPNSENSE_POLL_INTERVAL`: default `60s`, not below `10s`.
- `STRIX_BAN_SCHEDULE`, `STRIX_BAN_LOOKBACK`: decision 3.
- `STRIX_LINK_CAPACITY_BPS`: default `1000000000`, the value of `linkCapacityBitsPerSecond`.

Secrets and the URL are never logged. Errors name the alias and the HTTP status, not the request.

### 10. Peak bit rate from Mimir

The PromQL query, evaluated as an instant query at the time of the request, with `<range>` set to `24h`, `7d` or `30d`:

`max_over_time(sum(rate(lanius_bytes_total[5m]))[<range>:5m]) * 8`

The result is bits per second, rounded to the nearest integer; `null` when Mimir returns no sample, so that "not measured" is not shown as "no traffic". Verification status: **not verified** against the live Mimir (task 10.3). The query sums both directions (open question 6). The stats cache (5 minutes per range, `add-stats-api`) applies to the peak too.

### 11. API contract

Bot items (`GET /v1/bots`) and detail (`GET /v1/bots/{ip}`):

- `rateLimited`: boolean, `true` when the address has an open offense whose `ban_until` is in the future and the address is not suppressed.
- `rateLimitedSince`: `detected_at` of that open offense in the timestamp format of `firstSeen`, or `null`.
- `rateLimitedUntil`: `ban_until` of that open offense, or `null`.
- `rateLimitOffenses`: integer, the number of offense rows of the address with `detected_at` within the lookback window (0 when none).
- `bytesIn`, `bytesOut`: integers, bytes of all retained sessions of the bot; `null` when no session has a value.

Session items (detail): `bytesIn`, `bytesOut`, integers or `null`.

Filter: `GET /v1/bots?rate_limited=true` returns only bots with `rateLimited` `true`. Any other value and a repeated parameter answer 400 with the error body of the other endpoints. The filter combines with the other filters as an AND.

Stats (`GET /v1/stats`):

- `totals.bytesIn`, `totals.bytesOut`: integers as in decision 7, or `null`.
- `rateLimitedSources`: integer, the number of open offenses with `ban_until` in the future, excluding suppressed addresses, independent of the range.
- `peakBitsPerSecond`: integer or `null` (decision 10).
- `linkCapacityBitsPerSecond`: integer from configuration.
- `trafficBasis`: the string `payload-estimate`.

Freshness: ban state is up to one poll interval old, plus up to 60 seconds of cache for bot views. The response does not carry the time of the last successful poll; the metric does.

## Backend queries

| Query | Where | Verified against a live backend |
|---|---|---|
| `GET /api/firewall/alias_util/list/lanius_abuse?rowCount=-1` with Basic auth | OPNsense fw01 | No. Endpoint and response shape verified in the OPNsense source and documentation. Live check: task 10.1. |
| `POST /api/firewall/alias_util/delete/lanius_abuse` with form field `address` | OPNsense fw01 | No. Endpoint, method, field and `status` values verified in the source. Live check: task 10.1. |
| `POST /api/firewall/alias_util/add/lanius_abuse` with form field `address` | OPNsense fw01 | No. Endpoint, field and `status` values verified in the source. Live check: task 10.1. |
| `max_over_time(sum(rate(lanius_bytes_total[5m]))[<range>:5m]) * 8` | Mimir, instant query | No. Live check: task 10.3. |
| Offense insert, expiry update, `unban` update in one transaction per cycle | PostgreSQL | No. Tested against PostgreSQL through Testcontainers (tasks 5 and 6). |
| `SUM(bytes_in)`/`SUM(bytes_out)` over `sessions` by `started_at` | PostgreSQL | No. Plan check in task 6.8. |
| Loki | none added | Not applicable. Lanius's `disconnect` attribute names are provisional until `measure-connection-traffic` is deployed. |

## Consequences

- Positive: the firewall keeps doing detection and enforcement; Strix adds the memory (offense counts) and the expiry, and bans get longer for repeat offenders.
- Positive: the reconciler is Git-managed and tested; fw01 gets no script, and the history is in PostgreSQL.
- Positive: the public API never touches the firewall, so a firewall outage cannot break the site.
- Positive: traffic fields are nullable, so the change is correct before Lanius sends bytes.
- Negative: the key can add and delete entries of `lanius_abuse`, and its privilege may be broader than that alias (open question 2).
- Negative: a filter reload that empties the table lifts the bans until the next cycle re-adds them, at most one poll interval (decision 4, step 4; open question 4).
- Negative: the database now decides, so a PostgreSQL restore to an older state can re-open or re-count offenses; the restore procedure of CloudNativePG applies.
- Negative: the history holds more addresses than the `bots` table (sources that never reached Lanius), so the stats and the bot list can disagree on the count of bots (open question 5).

## Open questions

1. **Network reachability of the fw01 API from the `lanius` namespace.** The NetworkPolicy must allow egress to `10.200.2.1:443` only. Check that the cluster's default-deny egress applies to the namespace and that the fw01 certificate covers the address `10.200.2.1` (SAN) or the CA file is provided. Owner: Kubernetes-FLUX.
2. **The privilege of the API user (manual operator step).** Read the OPNsense privilege that covers `/api/firewall/alias_util/*` on fw01 (System ▸ Access ▸ Users, effective privileges of the key's user). If it also covers `add`, `flush` or other aliases, record the risk in the pull request. Strix never creates users.
3. **Paging.** Confirm on fw01 that `rowCount=-1` returns every row. If it does not, the poller pages with `current` and `rowCount` until `rows` is complete.
4. **Filter reload clears the table.** If a filter reload or an alias change empties the pf table, the open bans stay open in the database and the reconciler re-adds them in the next cycle (decision 4, step 4). Measure on fw01 how long the table stays empty and whether the re-add restores the entries (task 10.5). The gap is at most one poll interval.
5. **Rate-limited sources without a bot row.** A source may enter the table before it has any session in Lanius, so it has no `bots` row, no ASN and no country. Options: (a) count it in `rateLimitedSources` only, as proposed; (b) create a bot row with zero sessions. (b) would invent a profile with no data, so (a) is proposed. The maintainer confirms (a).
6. **Peak per direction.** The query sums inbound and outbound bytes. A full-duplex 1 Gbit/s link has capacity per direction, so the comparison with `linkCapacityBitsPerSecond` might use the larger of the two directions (`max(sum by (direction)(...))`). Decide with the maintainer before the stats are shown as saturation.
7. **Open sessions.** A session whose disconnect record never arrives (Lanius restart) has no bytes and counts as zero in the totals. Confirm that the undercount is acceptable for the website's estimate.
8. **Closed (2026-12-06): suppression and privacy.** Suppressed addresses stay enforced and are hidden from public output and from the counts (decision 4). The website's privacy text must say, in one sentence: "Source addresses that our firewall temporarily blocked for abusive connection rates are stored for up to 365 days for IT security research and to enforce those blocks, and they are not shown on this site once they have been suppressed."
9. **Escalation constants.** The defaults (1 h, 6 h, 24 h, 7 d, 30 d; lookback 30 d) are the maintainer's decision of 2026-12-06. Confirm that the 365-day retention of offense rows is compatible with the 30-day lookback (it is, since the lookback only reads the last 30 days).
