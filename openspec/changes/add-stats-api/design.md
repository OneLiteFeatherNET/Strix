## Context

The Lanius honeypot (change `add-honeypot-server`) writes two kinds of telemetry through Grafana Alloy: aggregate counters in Mimir (365 days retention) and one log record per event in Loki (7 days retention). Every event record carries a session identifier, one TCP connection per session, and the source address. A `disconnect` record closes the session.

Strix serves two kinds of public data:

- **statistics**: totals, a time series and top lists from Mimir;
- **per-bot profiles**: for each source address, what it did and when. Loki cannot hold that for 365 days, and it cannot answer lookups by address efficiently.

Strix therefore has a durable store (PostgreSQL), an ingester that copies events from Loki into it, and read endpoints over both. It is a Go service that reads Mimir, Loki and PostgreSQL and serves JSON.

Facts that shape the design, checked on the live cluster and in the repository (2026-12-05):

- Mimir gateway: `mimir-gateway.grafana.svc.cluster.local`, port 80, Prometheus API under `/prometheus`. Multitenancy is off.
- Loki gateway: `loki-gateway.grafana.svc.cluster.local`, port 80, API under `/loki`. `auth_enabled: false`, so no tenant header. `retention_period: 168h`.
- Retention: Mimir `compactor_blocks_retention_period: 365d`.
- Loki's default `max_entries_limit_per_query` is 5000 lines per request. The ingester pages below that limit.
- Alloy `otelcol.exporter.prometheus` maps `service.name` to the `job` label and `service.instance.id` to `instance` (Context7, Grafana Alloy docs). `add_metric_suffixes` defaults to true, which adds type and unit suffixes; the `_total` suffix of a monotonic counter is the OTLP-to-Prometheus rule and is confirmed by the synthetic check (Kubernetes-FLUX task 1.3).
- Alloy `otelcol.exporter.loki` does not turn log attributes into Loki labels by default; it needs the hint attributes `loki.resource.labels` and `loki.attribute.labels` (Context7). The Loki line format and the default stream labels are not confirmed by the documentation that was available, so the Loki selector and the JSON field names in this design are provisional until the synthetic check in Kubernetes-FLUX `add-minecraft-honeypot` task 1.3 has confirmed them.
- The CloudNativePG cluster in `feather-core` is provisioned by `add-minecraft-honeypot`. Its PostgreSQL version and backup setup are not checked in this change.

## Goals / Non-Goals

**Goals**

- `GET /v1/stats?range=24h|7d|30d` returns the statistics document for the website.
- `GET /v1/bots`, `GET /v1/bots/{ip}` and `GET /v1/activity` show, per bot, its full source address, its network and country, when it was first and last seen, the furthest step it reached, and its recent sessions with their events.
- Every event that Loki holds is stored, and no event is lost across a restart, a replica change or a Loki or database outage shorter than Loki's seven days.
- Passwords are never stored or returned. Text sent by bots is returned as plain JSON strings.
- A small dependency set: the Go standard library plus the PostgreSQL driver `pgx/v5`.

**Non-Goals**

- Writing to Lanius, Loki or Mimir.
- Authentication: the documents are public by design. Access control, if ever needed, is an Ingress decision.
- Real-time data: ingestion lags by about one minute, and the bot views are cached for 60 seconds.
- Retention beyond 365 days, and archives.
- Alerting, dashboards or a Grafana datasource for humans.

## Response contract

### Statistics: `GET /v1/stats`

```json
{
  "generatedAt": "2026-12-05T12:00:00Z",
  "range": "7d",
  "totals": { "handshakes": 0, "statusPings": 0, "loginAttempts": 0, "commands": 0,
              "chatMessages": 0, "payloads": 0, "uniqueSources": 0 },
  "series": { "step": "6h", "points": [ { "t": "2026-11-28T12:00:00Z", "statusPings": 0, "logins": 0 } ] },
  "topCountries":     [ { "key": "US", "count": 0 } ],
  "topClientBrands":  [ { "key": "fabric", "count": 0 } ],
  "topCommands":      [ { "key": "op", "count": 0 } ],
  "protocolVersions": [ { "key": "774", "count": 0 } ],
  "payloadKinds":     [ { "key": "jndi", "count": 0 } ]
}
```

- Ranges and steps: `24h` gives `1h`, `7d` gives `6h`, `30d` gives `1d`. The default is `7d`. Any other value returns `400`.
- Counts are integers, rounded from the backend value. Top lists have at most 10 entries, sorted by count descending, ties by key ascending. `topCountries` never contains `unknown`.
- `uniqueSources` comes from PostgreSQL for every range (decision 4). It is `null` only when that query fails; the other fields are still served.
- Error bodies are JSON: `{"error": "<text>"}`. `400` for an invalid parameter, `405` for other methods, `503` only when there is no last good value.

### Bot list: `GET /v1/bots`

Query parameters (anything else is ignored; a repeated parameter returns `400`):

- `sort`: `last_seen` (default), `first_seen` or `sessions`.
- `stage`: `ping`, `login`, `chat_or_command` or `payload` (the furthest step, see the bot-profiles spec).
- `country`: a two-letter ISO code, upper or lower case.
- `q`: 1 to 64 characters. Matches the start of the address, or a case-insensitive part of the organisation name. `LIKE` metacharacters are escaped.
- `limit`: 1 to 100, default 50.
- `cursor`: opaque, from the previous page's `nextCursor`. A malformed cursor returns `400`.

```json
{
  "generatedAt": "2026-12-05T12:00:00Z",
  "items": [
    { "ip": "203.0.113.7", "asn": 64500, "asOrg": "Example Hosting", "country": "DE",
      "firstSeen": "2026-12-01T08:12:00Z", "lastSeen": "2026-12-05T11:58:00Z",
      "sessions": 12, "maxStage": "login", "lastBrand": "vanilla",
      "usernames": ["steve", "alex"] }
  ],
  "nextCursor": "eyJzIjoi..."
}
```

`nextCursor` is `null` on the last page. `usernames` holds at most 5 entries, the most recent first.

### Bot detail: `GET /v1/bots/{ip}`

The `ip` is parsed as an address and returned in canonical form. A zone suffix, a port or any other text returns `400`. An address that is not known, or that is suppressed (decision 11), returns `404`.

```json
{
  "generatedAt": "2026-12-05T12:00:00Z",
  "ip": "203.0.113.7", "asn": 64500, "asOrg": "Example Hosting", "country": "DE",
  "firstSeen": "2026-12-01T08:12:00Z", "lastSeen": "2026-12-05T11:58:00Z",
  "sessions": 12, "maxStage": "login", "lastBrand": "vanilla", "usernames": ["steve", "alex"],
  "recentSessions": [ { "...": "session item, see below" } ]
}
```

`recentSessions` holds at most 20 session items, newest first. Each session item holds at most 200 events, the first 200 in time order.

### Session item

The session item is used in bot detail (`recentSessions`) and, without `events` and with the bot fields added, in the activity feed. Key names are exact and camelCase. Absent values are `null`, never omitted. `endedAt` and `durationMs` are `null` while a session has no `disconnect` record.

```json
{
  "sessionId": "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182",
  "startedAt": "2026-12-05T11:58:00Z",
  "endedAt": "2026-12-05T11:58:04Z",
  "durationMs": 4120,
  "protocolVersion": "774",
  "intent": "login",
  "serverAddress": "play.example.net",
  "username": "steve",
  "brand": "vanilla",
  "stage": "login",
  "events": [
    { "t": "2026-12-05T11:58:01Z", "event": "login", "command": "login", "text": null,
      "payloadKind": null, "payloadSource": null }
  ]
}
```

Each event in `events` has exactly the keys `t`, `event`, `command`, `text`, `payloadKind` and `payloadSource`.

### Activity feed: `GET /v1/activity`

`limit` is 1 to 100, default 50. The response lists the newest sessions across all bots, newest first. Each item is a session item without `events`, plus the bot's `ip`, `country`, `asn` and `asOrg`:

```json
{
  "generatedAt": "2026-12-05T12:00:00Z",
  "items": [
    { "sessionId": "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182",
      "startedAt": "2026-12-05T11:58:00Z", "endedAt": "2026-12-05T11:58:04Z", "durationMs": 4120,
      "protocolVersion": "774", "intent": "login", "serverAddress": "play.example.net",
      "username": "steve", "brand": "vanilla", "stage": "login",
      "ip": "203.0.113.7", "country": "DE", "asn": 64500, "asOrg": "Example Hosting" }
  ]
}
```

Suppressed addresses are not listed (decision 11).

### Common rules

- Every successful response carries `generatedAt`, the time of the backend fetch in UTC, to the second.
- Statistics carry `Cache-Control: public, max-age=300`. Bot list, bot detail and activity carry `Cache-Control: public, max-age=60`. Error responses carry `Cache-Control: no-store`.
- Text from bots (`usernames`, `text`, `command`, `serverAddress`, `lastBrand`, `brand`) is always a JSON string, never HTML. It is returned as stored (decision 8 and the bot-profiles spec define what is stored).

## Database

### Schema

The first migration creates the following tables. Types are PostgreSQL types; `inet` is written and read as `netip.Addr` through `pgx/v5`.

```sql
CREATE TABLE bots (
  ip          inet PRIMARY KEY,
  asn         integer,
  as_org      text,
  country     char(2),
  first_seen  timestamptz NOT NULL,
  last_seen   timestamptz NOT NULL,
  sessions    integer NOT NULL,
  max_stage   smallint NOT NULL,      -- 1 ping, 2 login, 3 chat_or_command, 4 payload
  last_brand  text,
  usernames   text[] NOT NULL DEFAULT '{}'   -- 20 most recent distinct; the API shows 5
);

CREATE TABLE sessions (
  session_id       uuid PRIMARY KEY,
  ip               inet NOT NULL REFERENCES bots (ip),
  started_at       timestamptz NOT NULL,
  ended_at         timestamptz,
  duration_ms      integer,           -- from the disconnect record
  protocol_version text,
  intent           text,
  server_address   text,
  username         text,
  brand            text,
  stage            smallint NOT NULL
);

CREATE TABLE events (
  id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  dedup_key      bytea NOT NULL UNIQUE,
  session_id     uuid NOT NULL REFERENCES sessions (session_id),
  ip             inet NOT NULL,
  ts             timestamptz NOT NULL,
  event          text NOT NULL,       -- handshake, login, client_brand, chat, command, payload, disconnect
  command        text,
  text           text,                -- at most 256 characters, NUL removed
  payload_kind   text,
  payload_source text
);

CREATE TABLE ingest_cursor (
  name       text PRIMARY KEY,        -- one row, 'loki-lanius'
  position   timestamptz NOT NULL,    -- microsecond precision; the overlap covers rounding
  updated_at timestamptz NOT NULL
);

CREATE TABLE suppressed_ips (
  ip         inet PRIMARY KEY,
  reason     text NOT NULL,           -- 1 to 200 characters, set by the operator
  created_at timestamptz NOT NULL DEFAULT now()
);
```

`bots.country` is upper case. `bots.sessions`, `bots.max_stage`, `bots.last_brand` and `bots.usernames` are derived from `sessions` (decision 8, step 5).

### Indexes

```sql
CREATE INDEX bots_last_seen_idx     ON bots (last_seen DESC, ip);
CREATE INDEX bots_first_seen_idx    ON bots (first_seen DESC, ip);
CREATE INDEX bots_sessions_idx      ON bots (sessions DESC, ip);
CREATE INDEX sessions_ip_started_idx ON sessions (ip, started_at DESC);
CREATE INDEX sessions_started_idx    ON sessions (started_at DESC);
CREATE INDEX events_session_ts_idx   ON events (session_id, ts);
CREATE INDEX events_ip_ts_idx        ON events (ip, ts);
CREATE INDEX events_ts_idx           ON events (ts);
```

- `bots_last_seen_idx` serves the default bot list and its keyset pagination.
- `events_ip_ts_idx` serves the removal of one address and per-address time bounds. No endpoint reads events by address alone.
- `events_session_ts_idx` serves the timeline in bot detail.
- `events_ts_idx` serves the retention delete and the statistics unique-source count.
- `dedup_key` is unique, which gives the idempotency index for ingestion.

### Query plans

Every bot query and the activity feed exclude suppressed addresses with an anti-join on `suppressed_ips`, whose primary key is `ip`. The plans below are the intended shapes. They are checked with `EXPLAIN (ANALYZE, BUFFERS)` on staging data before the release (tasks 10.5).

| Endpoint or job | Query shape | Index | Expected plan |
|---|---|---|---|
| `GET /v1/bots` (sort `last_seen`) | `SELECT … FROM bots WHERE (last_seen, ip) < ($1, $2) [AND max_stage = $3] [AND country = $4] [AND (ip::text LIKE $5 OR as_org ILIKE $6)] ORDER BY last_seen DESC, ip DESC LIMIT 51` | `bots_last_seen_idx` | Index scan in order, keyset condition on the index, stops after 51 rows. Filters apply while scanning. A rare filter scans more rows; at honeypot volume that is acceptable. A partial index follows only if the plan shows a problem. |
| `GET /v1/bots` (sort `first_seen`, `sessions`) | Same shape, ordered by that column | `bots_first_seen_idx`, `bots_sessions_idx` | As above. |
| `GET /v1/bots/{ip}` | `SELECT … FROM bots WHERE ip = $1`; then `SELECT … FROM sessions WHERE ip = $1 ORDER BY started_at DESC LIMIT 20`; then `SELECT … FROM events WHERE session_id = ANY($1) ORDER BY session_id, ts` | primary key; `sessions_ip_started_idx`; `events_session_ts_idx` | Index lookup, index scan of 20 rows, then one index range per session. |
| `GET /v1/activity` | `SELECT … FROM sessions s JOIN bots b USING (ip) ORDER BY s.started_at DESC LIMIT 50` | `sessions_started_idx` | Index scan in order, nested loop into `bots` by primary key, stops after 50 rows. |
| Statistics `uniqueSources` (decision 4) | `SELECT count(DISTINCT ip) FROM events WHERE event = 'handshake' AND ts >= $1` | `events_ts_idx` | Index range scan over the window, hash aggregate on `ip`. If this is slow on 30 days, count over `sessions` instead (fewer rows, same addresses). |
| Ingestion write (per batch) | `INSERT INTO sessions … ON CONFLICT (session_id) DO UPDATE …`; `INSERT INTO events … ON CONFLICT (dedup_key) DO NOTHING`; then the derived bot row per touched address from `sessions_ip_started_idx` | unique keys; `sessions_ip_started_idx` | Primary key and unique-key lookups, one index range per touched address. |
| Retention (daily) | `DELETE FROM events WHERE ts < $1` in chunks; `DELETE FROM sessions WHERE started_at < $1` in chunks; `DELETE FROM bots WHERE last_seen < $1` | `events_ts_idx`, `sessions_started_idx`, `bots_last_seen_idx` | Index range deletes in chunks of 10 000 rows, one transaction per chunk. Events are deleted before sessions because of the foreign key. |

## Decisions

### 1. Durable store: PostgreSQL

**Status:** accepted. Supersedes the decision to keep no database.

**Context and problem:** Loki keeps seven days of events. The per-bot view needs 365 days, lookups by address, sorting by last seen and keyset pagination. Mimir holds counters only; putting addresses into metric labels would explode cardinality and the telemetry contract forbids it.

**Decision drivers:**

- 365 days of retention with indexed lookups by address and by time.
- A store the cluster already operates and backs up, with a known operator.
- A small operational surface: no new engine for a volume of this size.

**Considered options:**

- **A. PostgreSQL**, as a CloudNativePG cluster in `feather-core`, provisioned by `add-minecraft-honeypot`. Chosen.
- **B. Loki only, with the retention raised to 365 days.** A lookup by address scans a year of lines per request. The retention change applies to the shared logging store for every service. Sorting by last seen and keyset pagination are not natural in LogQL.
- **C. ClickHouse.** Strong for aggregation at a much larger volume. It is a new engine with no existing instance, backups or operator, for a volume that PostgreSQL handles easily.

**Decision:** A.

**Consequences:** a new stateful component with backups, a schema and migrations (decision 9). Honeypot events now live in two places: Loki for seven days, PostgreSQL for 365 days. Mimir and the statistics queries are unchanged.

### 2. Queries and series shape

**Context and problem:** each statistics figure is a PromQL expression over a window. The queries must return the same numbers as the labels of the honeypot's telemetry contract.

**Queries** (`J` is `job="<STRIX_JOB>"`, `R` is the range, `S` is the step; Mimir queries use the instant API unless a series is needed):

| Field | Query |
|---|---|
| `totals.handshakes` | `sum(increase(lanius_handshakes_total{job="lanius"}[R]))` |
| `totals.statusPings` | `sum(increase(lanius_handshakes_total{job="lanius",intent="status"}[R]))` |
| `totals.loginAttempts` | `sum(increase(lanius_handshakes_total{job="lanius",intent="login"}[R]))` (definition open, see Open Questions) |
| `totals.commands` | `sum(increase(lanius_commands_total{job="lanius"}[R]))` |
| `totals.chatMessages` | `sum(increase(lanius_chat_messages_total{job="lanius"}[R]))` |
| `totals.payloads` | `sum(increase(lanius_payloads_total{job="lanius"}[R]))` |
| `series.points[].statusPings` | range query, step S: `sum(increase(lanius_handshakes_total{job="lanius",intent="status"}[S]))` |
| `series.points[].logins` | range query, step S: `sum(increase(lanius_logins_total{job="lanius"}[S]))` |
| `topCountries` | `topk(10, sum by (country) (increase(lanius_handshakes_total{job="lanius",country!="unknown"}[R])))` |
| `topClientBrands` | `topk(10, sum by (brand) (increase(lanius_client_brands_total{job="lanius"}[R])))` |
| `topCommands` | `topk(10, sum by (command) (increase(lanius_commands_total{job="lanius"}[R])))` |
| `protocolVersions` | `topk(10, sum by (protocol_version) (increase(lanius_handshakes_total{job="lanius"}[R])))` |
| `payloadKinds` | `topk(10, sum by (kind) (increase(lanius_payloads_total{job="lanius"}[R])))` |
| `totals.uniqueSources` | PostgreSQL, see decision 4 |

Notes:

- `increase()` extrapolates and returns floats; the response rounds them.
- Mimir sums the series of all replicas, so a rolling update does not split a figure.
- Start-timestamp ingestion is off in Alloy. `increase()` therefore does not count the first value of a new series. The effect is one sample per series and is accepted; the statistics notes on the website state it.
- The Loki selector and the JSON field names used by ingestion are provisional (decision 8, Open Questions).

### 3. Caching: in-process, per key, with stale-on-error

**Context and problem:** a browser visit or an edge cache miss must not run a backend round each time. Several concurrent requests must share one backend round, and a backend outage must not produce a request storm. The bot endpoints accept query parameters, so the number of keys is not fixed.

**Decision drivers:** the freshness contracts (five minutes for statistics, 60 seconds for bot views); no shared cache store; predictable load on Mimir, Loki and PostgreSQL; bounded memory; a clock that tests can control.

**Considered options:**

- **A. In-process cache per key, singleflight collapse, stale value on error, 30-second backoff after a failed fetch, bounded key count.** Chosen.
- **B. Cloudflare cache in front of Strix only.** It helps browsers but does not protect the backends against concurrent misses, and it does not serve stale values during an outage.
- **C. Background refresher.** It keeps data warm, but it runs queries nobody asked for and needs a shutdown story.

**Decision:** A. The key for statistics is the range. The key for bot endpoints is the validated path with its sorted query parameters. Statistics live five minutes, bot endpoints and activity live 60 seconds. Concurrent requests for a key wait for the same fetch. A failed fetch is retried no sooner than 30 seconds later; meanwhile the last good value is served with its original `generatedAt`, or `503` if there is none. The bot-endpoint cache holds at most 256 keys and evicts the least recently used one. `400` and `404` results are never stored.

**Consequences:** each replica has its own cache; two replicas can show slightly different `generatedAt` values. The bot views can be up to 60 seconds old on top of the ingestion lag. An attacker who varies query parameters causes at most one backend round per key per 60 seconds, and the bounded cache keeps memory fixed.

### 4. `uniqueSources` comes from PostgreSQL

**Context and problem:** counting unique addresses with a LogQL query over seven days of Loki creates one series per address and runs into Loki's default series limit on any real week of traffic. It cannot cover 30 days. The events are in PostgreSQL for 365 days.

**Options:**

- **A. Count distinct addresses of handshake events in PostgreSQL, for every range.** Chosen.
- **B. A LogQL query, best effort, `null` for 30 days.** Fragile, and it cannot answer the 30-day range.
- **C. Drop the field.** Simplest, but the figure is the most intuitive one for the website.

**Decision:** A. `uniqueSources` is `count(DISTINCT ip)` over handshake events with `ts` in the range (query in the Query plans table), excluding suppressed addresses (decision 11). If that query fails, the field is `null` and the other figures are served.

**Consequences:** no LogQL query counts addresses. The website renders `null` as "not available", not as zero.

### 5. Public route: Cloudflare Tunnel Ingress

**Context and problem:** Launchpad runs on Cloudflare Workers, and the browser calls the API, so the endpoints need a public HTTPS hostname. The bot endpoints now publish addresses, so the route must be exact about what it exposes.

**Options:**

- **A. Ingress with `ingressClassName: cloudflare-tunnel`, host `api-lanius.onelitefeather.net`, path prefixes `/v1/stats`, `/v1/bots` and `/v1/activity`.** Chosen. It is the pattern of `menura`, `blackhole` and the OTLP intake. The tunnel controller creates the DNS record and the tunnel route. The Ingress `Prefix` type matches whole path elements, so `/v1/bots` covers `/v1/bots/{ip}` but not `/v1/botsx`.
- **B. Envoy Gateway HTTPRoute behind the Helsinki reverse proxy.** The public path would run through the reverse proxy on the Helsinki side (65.108.236.147), which is not managed by GitOps.
- **C. Cloudflare Access in front.** Not appropriate for public data, and the website could not call it.

**Decision:** A. `/healthz` and `/readyz` are not published.

**Consequences:** the tunnel connectors run in `fr01`, close to Strix and the backends. The NetworkPolicy must admit the connector pods (Kubernetes-FLUX). Rate limiting of the public paths at the Cloudflare edge is recommended and is a Kubernetes-FLUX decision (Open Questions).

### 6. CORS allowlist

**Context and problem:** Launchpad's browser code calls the endpoints from the website origin. The data is public, so the question is only which browser origins may read it.

**Decision:** `STRIX_ALLOWED_ORIGINS` is a comma-separated list. An origin in the list receives `Access-Control-Allow-Origin` with that origin, and every response carries `Vary: Origin`. Other origins still receive the document, but without the header, so browsers refuse to read it. A simple `GET` needs no preflight; `OPTIONS` returns `405`. The rule applies to all public paths.

**Consequences:** a new frontend origin, for example a preview deployment, needs a configuration change.

### 7. Dependencies and driver: `pgx/v5`

**Context and problem:** a durable store needs a PostgreSQL driver. A small dependency set is still a goal.

**Considered options:**

- **A. `pgx/v5` with `pgxpool` for the API and the ingester's writes, and one dedicated connection for the leader lock.** Chosen. Native types: `inet` as `netip.Addr`, `uuid`, `timestamptz`, text arrays, `bytea`. No `database/sql` layer.
- **B. `database/sql` with `lib/pq`.** The `lib/pq` project is in maintenance mode upstream, and the `database/sql` layer hides the native types that the schema relies on.
- **C. An ORM or query builder.** Adds a dependency and a second description of the schema for a handful of queries.

**Decision:** A. The rest of the service uses the standard library: `net/http` with `net/netip` for address parsing, `encoding/json`, `log/slog`, `embed`, `crypto/sha256`, `context` and `time`. Routing uses `net/http` patterns, as before.

**Consequences:** two modules in `go.mod` beyond the standard library: `github.com/jackc/pgx/v5` and its transitive packages.

### 8. Ingestion: poll Loki with a persisted cursor

**Context and problem:** the events exist in Loki for seven days. Strix must copy them into PostgreSQL without losing any, across restarts, outages and replica changes, and without slowing the honeypot.

**Options:**

- **A. Strix polls Loki `query_range` in forward direction from a persisted cursor, every 30 seconds.** Chosen.
- **B. Fork the OTLP stream in Alloy to Strix (push).** It changes the shared Alloy configuration that every service uses. A push fails while Strix is down, so events are lost unless Alloy buffers, and Strix joins the telemetry path as a second consumer.
- **C. Lanius writes to PostgreSQL directly.** It gives the honeypot database credentials and an egress path from the Helsinki edge zone (`hel01`, the high-risk zone) to the database in the cluster core. A compromised honeypot could then read or rewrite the store.

**Decision:** A. The mechanics:

1. **Query.** `GET {STRIX_LOKI_URL}/loki/api/v1/query_range` with `query={job="<STRIX_JOB>"}`, `direction=forward`, `start` = cursor, `end` = now minus 10 seconds, and `limit=5000`. Pages advance `start` past the last returned line.
2. **Overlap.** Alloy batches and retries, so lines can reach Loki slightly out of order. The next cursor is the newest timestamp read minus 60 seconds. Lines read twice are dropped by the dedup key.
3. **Dedup key.** `sha256` over the nanosecond timestamp, the session identifier, the event name and the attributes in canonical form (sorted keys). It is stored as `events.dedup_key`, which is unique.
4. **Atomic progress.** Sessions, events, derived bot rows and the new cursor are written in one transaction. The transaction begins with `LOCK TABLE suppressed_ips IN SHARE MODE`, so a suppression that commits concurrently either precedes the batch (its lines are skipped) or follows it (the operator command deletes the rows the batch wrote). A failed write leaves the cursor where it was, so the next cycle reads the same lines again.
5. **Derived bot rows.** For each address touched by the batch, the `bots` row is recomputed from `sessions` in the same transaction: first and last seen, session count, furthest stage, last brand and the 20 most recent distinct usernames. Recomputation is idempotent, and it stays correct after retention deletes old sessions.
6. **Stage.** A session's `stage` is the furthest step: `ping` for a status handshake; `login` for a login handshake or a login-type command; `chat_or_command` for chat or a command; `payload` for a payload detection. It only moves forward (`GREATEST` on upsert). `ended_at` and `duration_ms` are set from the `disconnect` record.
7. **Single ingester.** The ingester takes a PostgreSQL advisory lock with a fixed key on its dedicated connection (`pg_try_advisory_lock`). A replica without the lock serves the API and tries again on the next cycle. The lock ends with the connection, so a crashed leader hands over automatically.
8. **Outages.** If Loki is unreachable, the cursor stays, and retries back off up to five minutes. If PostgreSQL is unreachable, the transaction fails and the cursor stays. Lines are not lost while Loki still holds them: seven days. An outage longer than that loses the events that Loki has already dropped; the ingester logs at error level once the cursor is more than one hour behind.
9. **Bounded batches.** At most 5000 lines per request and 20 requests per cycle. If the cap is reached, the next cycle starts immediately instead of waiting 30 seconds.
10. **Validation.** A line whose `lanius.event` is unknown is skipped. A `client.address` that does not parse as an address is skipped. `lanius.text` is cut to 256 characters and NUL bytes are removed. For login, `l`, `register` and `reg` commands the text is dropped, even if one arrives. Lines from a suppressed address are skipped (decision 11).

**Consequences:** the lag is at most about 10 seconds plus the 30-second interval plus processing time. The overlap and the dedup key make re-reads safe. The Loki selector and the JSON field names are still provisional until the synthetic check of Kubernetes-FLUX task 1.3 (Open Questions).

### 9. Migrations: embedded SQL with a minimal runner

**Context and problem:** the schema is three tables, two lookup tables and a cursor. Changes are forward-only and small. Migrations must run once, even when several replicas start together.

**Considered options:**

- **A. SQL files in `internal/store/migrations/`, embedded with `embed`, applied by a small runner.** The runner keeps `schema_migrations (version integer primary key, applied_at timestamptz)`, applies each file in its own transaction under `pg_advisory_xact_lock`, and refuses to start when the database holds a version the binary does not know. Chosen.
- **B. goose.** Mature, supports embedded files and locking. It adds a dependency and its own conventions for a schema this small, and the locking it provides is needed here anyway.
- **C. Atlas, Flyway, or a Kubernetes Job before rollout.** A separate deployment step adds ordering to Flux that a replica can enforce itself.

**Decision:** A. The runner is about one file and has integration tests (group 5). Readiness stays `503` until migrations have run (service-health spec).

**Consequences:** migration rules are a team convention: forward-only, additive where possible, reviewed in the code pull request. Rollback of the image after a schema change is blocked by the version check and becomes a forward fix (Migration Plan).

### 10. Retention

**Context and problem:** the privacy promise is 365 days. Events, sessions and bot profiles must not outlive it.

**Decision:** a daily job deletes events and sessions that started or occurred more than 365 days ago, in chunks of 10 000 rows, events first because of the foreign key. It then deletes bot rows whose `last_seen` is older than the cutoff, which by then have no sessions left. The derived fields of bots that remain are recomputed for the touched addresses (decision 8, step 5). The cutoff is fixed in code, not configurable, so the published promise cannot drift by configuration.

**Consequences:** a bot first seen 400 days ago and seen again yesterday keeps its row, with `firstSeen` showing the first retained session. This is stated in the website's privacy notice.

### 11. Removal by suppression

**Context and problem:** a person whose address or account name appears in a bot profile can ask for removal. The website has no login and no write path, so removal must be an operator action with a durable record that keeps the address out.

**Options:**

- **A. A `suppressed_ips` table, written by an operator command, with no public endpoint.** Chosen.
- **B. A public removal form.** Anyone could remove any address, and the website would need a write path and an abuse process.
- **C. Delete the rows once, without a record.** The next batch from Loki would write them back.

**Decision:** A. The operator runs `strix suppress <ip> --reason <text>`, using `STRIX_DATABASE_URL`. In one transaction the command inserts the address into `suppressed_ips` (idempotent), and deletes its events, sessions and bot row. From then on the ingester skips every line from that address (decision 8, step 4), and every bot view excludes it. The reason is required, 1 to 200 characters, and is stored but never published.

**Consequences:** the bot views and `uniqueSources` drop a suppressed address within the cache lifetime (60 seconds for bot views, five minutes for statistics). The Mimir counters cannot be filtered per address, because the telemetry contract forbids address labels. Statistics totals and top lists therefore still include suppressed traffic (Open Questions).

## Configuration

Environment variables only:

- `STRIX_LISTEN`: default `:8080`.
- `STRIX_MIMIR_URL`: required, for example `http://mimir-gateway.grafana.svc.cluster.local/prometheus`.
- `STRIX_LOKI_URL`: required, for example `http://loki-gateway.grafana.svc.cluster.local`.
- `STRIX_DATABASE_URL`: required, a PostgreSQL connection URL supplied from a Kubernetes secret. Its value is never logged, and an error about it names only the variable.
- `STRIX_JOB`: default `lanius`. It selects the Loki stream and the Mimir `job` label.
- `STRIX_INGEST_INTERVAL`: default `30s`, at least `5s`.
- `STRIX_ALLOWED_ORIGINS`: optional, comma-separated.

An invalid value stops the start with a message that names the variable.

## Operations

- Probes: `GET /healthz` answers while the process runs. `GET /readyz` answers once the configuration is valid, the migrations have run and the handlers are wired.
- Logs: structured JSON through `log/slog`. No access log with client addresses. Ingestion logs counts per cycle, the cursor age, and the number of skipped lines by reason, never line content. Backend failures are logged with the name of the figure or step that failed.
- Operator command: `strix suppress <ip> --reason <text>` runs as a one-off process with `STRIX_DATABASE_URL` (decision 11). Running the binary without a subcommand starts the service. The command prints the number of deleted rows and never the reason.
- Shutdown: a termination signal stops the ingester and the retention job, releases the advisory lock, lets in-flight requests finish within ten seconds, and closes the pool.

## Risks / Trade-offs

- **Public IP addresses.** The bot views publish the addresses of the honeypot's visitors, with network, organisation and country. Some of those addresses belong to private people, for example home devices or residential proxies. Mitigations: legitimate-interest assessment documented beside the privacy notice; 365-day retention; removal by suppression (decision 11), which deletes the rows and keeps the address out; no search engine indexing of per-address pages (launchpad detail pages are `noindex`).
- **Bot-supplied text.** Usernames, chat and commands are typed by bots and can name real accounts of third parties. Mitigations: stored truncated to 256 characters with NUL bytes removed; returned as JSON strings; launchpad renders them as escaped plain text, never as links; no password is ever stored, and text for login commands is dropped at ingestion as well as at Lanius.
- **Stale or missing data.** A Mimir, Loki or PostgreSQL outage shows the last good answer, which may be hours old. `generatedAt` is in every document, and the website shows its age. An outage longer than Loki's seven days loses the events Loki has dropped; an error log is written once the cursor is more than one hour behind.
- **Suppressed traffic in statistics.** Mimir counters have no address labels, so suppression cannot remove a suppressed address from `totals` and the top lists. Only the per-bot views and `uniqueSources` drop it. This is a known gap, listed in Open Questions.
- **Query drift.** A rename of a metric or a label in Lanius silently changes a figure to zero. Mitigations: golden tests of the query strings (task 4.1), and the live check of Kubernetes-FLUX.
- **Load on bot endpoints.** The list accepts filters and cursors. Mitigations: `limit` of at most 100; keyset pagination; a 60-second cache with at most 256 keys; the `q` filter is capped at 64 characters.
- **Schema or migration failure.** A failed migration keeps readiness at `503`, so the rollout stops instead of serving an unmigrated schema.
- **Data volume.** 365 days of events grows with the honeypot's traffic. Mitigation: the indexes above, chunked retention deletes, and the query plan check (task 10.5). The growth is measured after the first month.
- **Sensitive data in the statistics document.** The statistics document is public. Mitigation: the response builder accepts only the typed fields of the contract, and a test asserts that no other key is produced (task 4.5).

## Migration Plan

1. Merge the proposal (`docs(openspec): propose add-stats-api`, updated by `docs(openspec): cover per-bot profiles in add-stats-api`).
2. Merge the code pull request `feat(api): serve honeypot statistics and bot profiles`.
3. Release 0.1.0 with release-please and publish the image (Kubernetes-FLUX `add-minecraft-honeypot`, group 2).
4. Deploy in the `lanius` namespace with the CloudNativePG cluster. Verify the migrations, then ingestion against live Loki with the synthetic records of Kubernetes-FLUX task 1.3, then with the honeypot's data. Verify the query plans (task 10.5).
5. Launchpad ships once Strix is live and has at least one day of data (launchpad change `add-threat-landscape-page`).

**Rollback:** remove the public route in Git (the Flux change) and the image tag can be pinned back. The migrations are forward-only, and the version check refuses a database schema newer than the binary, so a rollback past a schema change is a forward fix, not an image revert.

## Open Questions

1. `totals.loginAttempts`: the design uses handshakes with `intent="login"`. The contract's `logins` counter counts accepted logins. Confirm that the two are meant to differ.
2. The Loki selector and the JSON field names. The contract says `job="lanius"`, and the Loki stream may need a log hint, which would be a separate change `add-lanius-log-labels` in Kubernetes-FLUX (scope `observability`). The synthetic check (Kubernetes-FLUX task 1.3) decides which one is used. Ingestion and the golden tests follow its result.
3. Public hostname: `api-lanius.onelitefeather.net` (the `api-<product>` pattern used by `menura`) or a name that does not expose the product.
4. Rate limiting of the public paths at the Cloudflare edge. Recommended; decided in Kubernetes-FLUX.
5. Removal requests: who processes them and through which contact in the privacy notice. The technical step is suppression (decision 11); the channel is open.
6. Statistics totals and top lists include suppressed traffic, because Mimir counters carry no address. Accept that, or derive those figures from PostgreSQL, which is a larger change of decision 2.
