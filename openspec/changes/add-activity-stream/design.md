## Context

`add-stats-api` makes Strix a read API over PostgreSQL. One replica runs the ingester, which polls Loki and writes events, sessions and bot profiles. Every replica serves the public endpoints. Public responses are cached for 60 seconds, so a visitor sees new activity only after a reload and a cache expiry.

Facts that shape this design:

- The tunnel is a Cloudflare Tunnel Ingress. Cloudflare cuts idle connections after about 100 seconds.
- The browser's `EventSource` reconnects by itself after a dropped connection, using the `retry` field (default about 3 seconds). It does not reconnect after an HTTP error response such as `429` or `503`; it fires `error` and stops.
- PostgreSQL sits behind a PgBouncer session pooler. Session mode keeps `LISTEN` working on one dedicated connection.
- The ingester already writes in batches inside one transaction. A notification sent with `pg_notify` inside that transaction is delivered only when the transaction commits.
- The service has no metrics endpoint today (`add-stats-api`), so no gauge is added.
- `add-stats-api` sets the query end offset to 10 seconds before now and the poll interval to 30 seconds by default. This change lowers the default interval to 5 seconds.

## Goals / Non-Goals

**Goals**

- A visitor's open page shows a new bot within about 20 seconds of the event reaching Loki, without a reload.
- Every replica can serve the stream, so the tunnel can route to any of them.
- Memory and goroutines are bounded per replica and per client address, and a slow client cannot hold back the others.
- No text beyond what `GET /v1/bots` already publishes.

**Non-Goals**

- Bidirectional messages, replay of missed events, authentication, metrics, a push to clients that are not on the page.

## Decisions

### 1. Transport: Server-Sent Events (decided by the maintainer)

Data flows one way, from server to browser. SSE is plain HTTP with `text/event-stream`, goes through the Cloudflare Tunnel without a special setting, and gives the browser automatic reconnects and `Last-Event-ID` handling for free.

Options considered:

- **WebSocket.** Full duplex, which this feature does not need. It needs an upgrade handshake that the tunnel and any proxy in between must pass, its own keep-alive and reconnect logic in the page, and a separate server loop per connection to handle client frames that are never sent. It would be the right tool if the browser had to send data over the same channel. Rejected: the cost is higher and the gain is zero for this feature.
- **Plain polling of `GET /v1/bots` every few seconds.** Simplest, cacheable, no state on the server. Rejected as the primary transport: every visitor polls every few seconds, the 60-second bot-view cache hides changes for up to a minute, and the traffic scales with the number of visitors, not with the number of changes. It stays as the fallback in the launchpad page, because a stream can be refused by `429` or cut by a proxy.

Consequence: the server keeps one open response per stream, so the limits in decision 5 are needed.

### 2. Fan-out: `LISTEN`/`NOTIFY` with a load by address

The ingester notifies once per distinct address after the batch's inserts, inside the same transaction:

```sql
SELECT pg_notify('strix_bots', ip::text) FROM (SELECT DISTINCT ip FROM <batch rows>) AS changed;
```

Each replica runs one dedicated `LISTEN strix_bots` connection outside the pool's transaction mode. For each notification batch the replica collects the addresses it has received, removes duplicates, and runs one query for up to 500 of them:

```sql
-- the bot-list item query of add-stats-api, filtered by address; suppressed addresses excluded
... WHERE b.ip = ANY($1) AND NOT EXISTS (SELECT 1 FROM suppressed_ips s WHERE s.ip = b.ip)
```

The query is the one behind `GET /v1/bots`, so the stream item and the list item cannot diverge. It is not verified against a live backend in this proposal; the integration test (task group 6) runs it against Testcontainers PostgreSQL, and the live check (task group 8) runs it on the cluster.

Why this and not a table of changes or a poll of rows: `NOTIFY` is pushed, needs no extra table or cleanup job, and is transactional with the writes. Its payload is an address of at most 45 characters, far below the 8000-byte limit, and it is sent only on commit, so a rolled-back batch emits nothing. Dropped notifications are not a correctness problem: a stream is only a hint to refetch, and the list endpoint stays the source of truth (decision 6).

### 3. Ingest interval: configurable, default 5 seconds

`STRIX_INGEST_INTERVAL` defaults to 5 seconds, minimum 2 seconds, maximum 60 seconds. The minimum keeps Loki load bounded; the maximum keeps a misconfigured value from hiding activity for minutes. The bounded batch and the 10-second query end offset are unchanged.

Latency budget (Lanius event to browser):

| Step | Typical | Worst |
| --- | --- | --- |
| Alloy and Loki ingestion | a few seconds (not measured) | longer under load |
| Query end offset (`add-stats-api`) | 10 s | 10 s |
| Wait for the next poll | 2.5 s (mean of 0 to 5 s) | 5 s |
| Notify, load by address, fan-out | under 100 ms | under 500 ms |
| SSE delivery to the browser | under 100 ms | under 1 s |
| **Strix part, including the offset** | **about 13 s** | **about 16 s** |

So the expected end-to-end latency is **about 10 to 20 seconds**. The maintainer's first estimate of 5 to 15 seconds is reachable only if the query end offset is reduced, which this change does not do.

**Open question for the maintainer:** lower the 10-second query end offset (for example to 3 seconds)? That lowers latency by about 7 seconds, but events that Loki accepts late could be skipped by the forward cursor. The dedup key of `add-stats-api` already makes an overlap safe, so a smaller offset is possible, but the cursor rule needs its own review. Until that decision, the spec states 10 to 20 seconds.

### 4. Event format and identity

- Event name `bot`. `data` is one JSON object, the same as an item of `GET /v1/bots`, on one line.
- `id` is a per-replica sequence number starting at the process start time in milliseconds and incremented per event, so it is monotonic on one replica. It is not comparable across replicas, and the replica ignores the `Last-Event-ID` header it receives.
- The stream sends `retry: 3000` once on connect, so that a stream closed by the server (overflow, shutdown) reconnects after 3 seconds.
- No backlog on connect. A client that needs the current state loads `GET /v1/bots` and then subscribes; events between the two are not replayed, and the list is refetched on each reconnect. Because the list is the source of truth, a missed notification only delays the update until the next change of that bot.

### 5. Limits and client address

- `STRIX_STREAM_MAX` (default 500) caps the streams per replica. Over the cap: `429`.
- `STRIX_STREAM_MAX_PER_IP` (default 4) caps the streams per client address. Over the cap: `429`.
- Both answer `429` with `Retry-After: 30` and a body `{"error": "too many streams"}`. An `EventSource` will not retry after a `429`; the page falls back to polling.
- The client address comes from `CF-Connecting-IP` only when the TCP peer address (`RemoteAddr`) is inside `STRIX_TRUSTED_PROXIES`. The default is loopback and the private ranges (`10/8`, `172.16/12`, `192.168/16`, `fc00::/7`), which is the cluster network where `cloudflared` runs. Strix is not reachable from outside the cluster except through the tunnel, and Cloudflare overwrites `CF-Connecting-IP` with the real client address on its edge. Any other peer gets its `RemoteAddr`. Consequence: a client inside the cluster can spoof the header, which is accepted because the cluster is trusted.
- The limit checks run before the stream starts and release their slot when the handler returns, including on overflow and shutdown.

### 6. Slow subscribers

Each subscriber has a channel of 64 events. The broker sends without blocking: when the channel is full, the broker removes the subscriber and closes its stream. The client reconnects after `retry` and refetches the list, so the dropped events are recovered from the source of truth. Blocking instead would let one slow client delay every other subscriber on the replica.

### 7. Coalescing

The broker keeps, per address, the time of the last emitted event. A change within one second of that event is held and emitted at the end of that second with the newest loaded state. Timers come from an injected clock and ticker, so the tests run without sleeps. A change is never dropped by coalescing, only delayed by at most one second.

### 8. Shutdown

On `SIGTERM` the replica stops accepting new streams (`503` with `Retry-After: 5`, JSON body), closes every subscriber channel so that the handlers return, then calls `http.Server.Shutdown` with a 10-second deadline. The `terminationGracePeriodSeconds` in the Deployment is at least 15 seconds. A stream that ends this way is reconnected by the browser after `retry`.

### 9. Listener loss

If the dedicated `LISTEN` connection drops, notifications sent in the gap are lost. The replica closes all local streams (so the clients refetch the list on reconnect) and reconnects the listener with a backoff up to 30 seconds. The stream does not try to reconstruct the gap.

### 10. Observability

Logs record counts only: streams opened and closed, overflows, limit rejections, listener reconnects, notification batches and their size. No address, no username and no text appears in a log line. No metrics are added, because the service has no metrics endpoint.

## Verification status

- Backend queries: the `NOTIFY` statement and the address query are written against `add-stats-api`'s schema. Neither has been run against a live cluster yet. Both run in task group 6 against Testcontainers PostgreSQL.
- Cloudflare: whether the tunnel passes `text/event-stream` without buffering is not established by any document read here. It is verified in task group 8 with a stream through the public hostname (heartbeat every 25 seconds arrives in order and without delay).
- Latency: the table above is an estimate. Task group 8 measures the Lanius-to-browser time on the cluster and records it in the code pull request.

## Risks

- A proxy between Cloudflare and Strix that buffers the response. Mitigated by `X-Accel-Buffering: no`, by the heartbeat, and by the live check. If it buffers, the feature falls back to polling in the page.
- Notification storms when the ingester writes many bots at once. Mitigated by the per-batch deduplication, the 500-address query limit and the coalescing.
- A client behind a shared address that exceeds the per-address limit of 4 (for example a large office). It gets `429` and polls instead; the limit is a configuration value.
