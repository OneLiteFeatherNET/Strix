## Context

`add-stats-api` stores one row per source address in the `bots` table: `asn`, `as_org`, `country`, `first_seen`, `last_seen`, `sessions`, `max_stage` and `last_brand`. The bot list reads these rows; suppressed addresses are excluded through `suppressed_ips` in every public read. The website needs the same rows aggregated by network and by country, with a drill-down into one network.

Facts checked in the repository on the `main` branch (2026-12-06):

- `internal/store/migrate/migrations/0001_init.sql` defines `bots` with the primary key `ip inet`, the indexes `bots_last_seen_idx`, `bots_first_seen_idx` and `bots_sessions_idx`, and `country char(2)`. There is no index on `asn` or `country`.
- `max_stage` is a `smallint`: 1 `ping`, 2 `login`, 3 `chat_or_command`, 4 `payload`. The API maps it to the stage names.
- `internal/store/postgres/read.go` applies `NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = ...)` to every public read. `Suppress` deletes the bot row, sessions and events of a suppressed address in one transaction.
- `add-stats-api` states no numeric response-time target. Its cache rules (60 seconds for bot views, single-flight, stale-on-error, 503) are the only performance rules of the list endpoints.

## Decision drivers

- The website must get the whole network and country view in one request, without reading every bot.
- Suppressed addresses must never add to a group, and no address, username or bot text may appear in a group response.
- The group figures must be consistent with the bot list: a bot counted in a group is a bot row that `GET /v1/bots?asn=` returns.
- Load stays small: the cache, the single-flight rule and the bounded store from `add-stats-api` apply unchanged.
- No new dependency and no new background job.

## Considered options

1. **Aggregate in the browser** from `GET /v1/bots` pages. Rejected: many requests per visitor, and the figures depend on how many pages the browser reads.
2. **Group in PostgreSQL on request, from the `bots` table** (`GROUP BY` on the bot rows, cached for 60 seconds). Chosen.
3. **Precomputed group table** refreshed by the ingester after each batch. Rejected for now: it adds a second write path and a refresh rule that must agree with suppression and retention. Reconsider only if option 2 misses the response-time target after the index check below.
4. **Mimir series by ASN or by organisation.** Rejected: the stats design relies on country labels and on no address labels, and it does not define an ASN label. The group figures would then not match the bot list.

## Decision

Option 2. `GET /v1/groups` runs one parameterized query per distinct request. The grouping key is `asn` or `country`; bots with a NULL key are grouped under `unknown`. Suppressed addresses are excluded with the same `NOT EXISTS` as the other public reads.

The bot list gains `asn=<positive int>`, a parameterized condition `b.asn = $n`, validated with the same rules as the other filters (an empty, zero, negative, non-numeric or repeated value answers 400).

### Response contract of `GET /v1/groups`

Query parameters:

| Parameter | Values | Default | Other values |
|---|---|---|---|
| `by` | `asn`, `country` | none, required | 400 |
| `sort` | `bots`, `sessions`, `last_seen` | `bots` | 400 |
| `limit` | integer 1 to 100 | `50` | 400 |

All sorts are descending. Ties on the sort value are broken by `key` ascending. Keys are compared as text in byte order, so for `by=asn` the ASN `10` sorts before `2`, and `unknown` sorts after every digit key and every upper-case country code. This is deliberate: the rule is simple and the same for both `by` values; the website must not rely on numeric ASN order.

```json
{
  "generatedAt": "2026-12-06T10:00:00Z",
  "by": "asn",
  "items": [
    { "key": "64500", "asn": 64500, "asOrg": "Example Hosting", "country": null,
      "bots": 412, "sessions": 1930,
      "firstSeen": "2026-09-01T03:12:44Z", "lastSeen": "2026-12-06T09:58:10Z",
      "maxStage": "payload" },
    { "key": "unknown", "asn": null, "asOrg": null, "country": null,
      "bots": 17, "sessions": 52,
      "firstSeen": "2026-10-14T08:00:01Z", "lastSeen": "2026-12-05T22:41:00Z",
      "maxStage": "login" }
  ]
}
```

- `generatedAt` is the time at which the group figures were computed, RFC 3339 in UTC.
- `by` echoes the request.
- `key`: for `by=asn` the decimal ASN as a string; for `by=country` the ISO 3166-1 alpha-2 code in upper case; `unknown` for bots without the key.
- `asn` and `asOrg` are filled for `by=asn` only. `asOrg` is the `as_org` of the bot in the group with the most recent `last_seen` whose `as_org` is not NULL, and `null` when none has one.
- `country` is filled for `by=country` only.
- `bots` is the number of bot rows (addresses) in the group; `sessions` is the sum of their `sessions`; `firstSeen` is the minimum of their `first_seen`; `lastSeen` the maximum of their `last_seen`; `maxStage` the furthest `max_stage` of any bot in the group, mapped to `ping`, `login`, `chat_or_command` or `payload`.
- Integers are never rounded. No timestamp is shortened.
- The response has no `nextCursor`. The number of items is at most `limit`.
- No field carries an address, a username, a brand, a command or any other bot-supplied text. `asOrg` is operator data from the ASN database, not bot text.

Error bodies: a JSON object with an error message, as in the other endpoints, with `Cache-Control: no-store`.

### Query shape

One statement per request, with the grouping key as a parameter-free `CASE` expression, not as concatenated SQL:

- `visible` = `bots` rows without a matching `suppressed_ips` row;
- aggregate over `visible` grouped by the key: `count(*)`, `sum(sessions)`, `min(first_seen)`, `max(last_seen)`, `max(max_stage)`;
- `asOrg` taken from a `DISTINCT ON (key)` over rows with a non-NULL `as_org`, ordered by `last_seen DESC`, in the same statement;
- ordering by the sort column descending, then by the key ascending; `LIMIT` is a bound parameter.

The limit and the sort are validated before the query. Only the sort column is chosen from a fixed list in Go; no user text reaches the SQL text.

### Index decision

No index is added by default. The group query scans `bots` once per request. The `bots` table holds one row per address seen in the last 365 days, so a full scan with a hash aggregate is expected to stay well inside the cache-miss budget. The check is task 5.1 in `tasks.md`: `EXPLAIN (ANALYZE, BUFFERS)` on a seeded database for the group queries and the `asn` filter. If the plan misses the target, the candidate migration `0002_bot_groups.sql` adds:

- `bots_asn_idx ON bots (asn, last_seen DESC, ip DESC)` for the `asn` filter and for `by=asn` with the newest-first order;
- `bots_country_idx ON bots (country)` for `by=country`.

Both indexes are plain B-tree indexes on existing columns; they do not change any row.

### Response-time target

`add-stats-api` gives no numeric target for `/v1/bots`. This change uses the same wording for the group endpoint: a cached response is served from memory; an uncached response is one PostgreSQL query. The maintainer must confirm a numeric target before the code pull request is opened (open question 1).

## Backend queries

The group endpoint depends on one SQL statement against PostgreSQL (the `bots` and `suppressed_ips` tables). It depends on no PromQL or LogQL query. This change does not add a Mimir or Loki query.

Verification status: the statement is written against the `0001_init.sql` schema of the repository. It has **not** been run against a live database or against the live cluster; the plan check is part of the tasks.

## Consequences

- Positive: one request gives the network and country view; the bot list and the groups agree because both read the same rows and the same suppression rule.
- Positive: no new table, job or dependency.
- Negative: each uncached group request scans `bots`. The 60-second cache bounds this to one scan per distinct query per minute per replica.
- Negative: group keys are not cached across replicas; each replica computes its own copy.
- Negative: the text order of ASN keys looks odd (`10` before `2`). The website sorts for display if it needs numeric order.
- The bounded cache from `add-stats-api` (256 keys) holds group results too, so a burst of distinct group queries can evict bot-view entries. This is accepted; the cache stays bounded.

## Open questions

1. Response-time target for the group endpoint and for `/v1/bots?asn=`: the maintainer names a number (for example p95 on the live database). Until then the plan check proposes 200 ms of `EXPLAIN ANALYZE` execution time on the seeded database as the pass rule, which the maintainer confirms or replaces.
2. Whether the website needs `asOrg` for `by=country`: not in this contract; add it only if the website asks for it in its own proposal.
