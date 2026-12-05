## Why

The website shows the honeypot's bot activity, but it is a snapshot. A visitor who keeps the activity page open sees new bots only after reloading, and the page cannot tell that anything happened. The maintainer wants new bot activity to appear on the page live, without a reload, the way the rest of the page already shows the data.

BLUF: this change adds `GET /v1/activity/stream`, a Server-Sent Events (SSE) stream. Whenever the ingester stores a new or changed session for a bot, every open stream receives that bot's current list item (the same shape as an item of `GET /v1/bots`). Replicas share the changes through PostgreSQL `LISTEN`/`NOTIFY`, so a stream works on any replica. The ingest poll interval becomes configurable and defaults to 5 seconds, so new activity reaches the browser in about 10 to 20 seconds. Streams are limited per replica and per client address, and slow clients are disconnected instead of buffered without bound. The decision for SSE over WebSocket was taken by the maintainer: the data flows only from server to browser, the transport is plain HTTP through the Cloudflare Tunnel, and the browser's `EventSource` reconnects on its own.

**Commit type and scope:** `feat(api)`. The code pull request is titled `feat(api): stream bot activity as server-sent events`.

## What Changes

- **New endpoint `GET /v1/activity/stream`** that answers `text/event-stream`. It sends one event type, `bot`. Its `data` is one JSON item exactly as an item of `GET /v1/bots` (same fields, same names, same rules for `usernames`). Its `id` is a per-replica sequence number. Clients get no backlog on connect and `Last-Event-ID` is ignored; the initial list is loaded from `GET /v1/bots`.
- **Coalescing:** at most one `bot` event per bot IP per second. If more changes arrive inside that second, the last state is sent at the end of the second. No change is dropped.
- **Heartbeat:** a comment line `: ping` every 25 seconds keeps the connection active through the tunnel, which cuts idle connections after about 100 seconds.
- **Fan-out across replicas:** the ingester runs `pg_notify('strix_bots', <ip>)` inside the transaction that stores a batch, once per distinct address. Every replica holds one `LISTEN` connection. On a notification it loads the changed bot rows by address in one query per notification batch and hands the items to its local subscribers. Suppressed addresses are never loaded, so they are never emitted.
- **Configurable ingest interval:** `STRIX_INGEST_INTERVAL` moves from the default of 30 seconds to 5 seconds, with a minimum of 2 seconds and a maximum of 60 seconds. The bounded batch stays as it is.
- **Abuse limits:** at most `STRIX_STREAM_MAX` streams per replica (default 500) and at most `STRIX_STREAM_MAX_PER_IP` per client address (default 4). Over a limit the server answers `429` with a JSON error body and `Retry-After`. The client address is taken from `CF-Connecting-IP` only when the TCP peer is in `STRIX_TRUSTED_PROXIES` (default: loopback and the private ranges, that is, the cluster network where `cloudflared` runs); otherwise it is the TCP peer address.
- **Slow clients:** each subscriber has a buffer of 64 events. When it overflows, the server closes that stream. `EventSource` reconnects on its own, and the client refetches the list.
- **Shutdown:** on `SIGTERM` the replica stops accepting streams and ends the open ones within 10 seconds.
- **CORS and headers** as for the other public endpoints: origins from `STRIX_ALLOWED_ORIGINS` are echoed back; an `Origin` header that is not on the allowlist answers `403`; a request without `Origin` (non-browser clients) is served. The response carries `Cache-Control: no-store` and `X-Accel-Buffering: no`.
- **Logs:** counts only (streams opened and closed, overflows, limit rejections, notification batches). No address is logged.

## Latency

Expected end to end, from a Lanius event to the browser: Alloy and Loki ingestion (a few seconds, not measured here) plus the ingester's query end offset of 10 seconds (fixed by `add-stats-api`) plus the poll wait of 0 to 5 seconds plus the notification and query (milliseconds). The result is about 10 to 20 seconds, which is above the 5 to 15 seconds in the maintainer's first estimate. The difference is the 10-second end offset, which this change keeps. See `design.md` for the budget and the open question on that offset.

## Capabilities

### New Capabilities

- `bot-activity-stream`: the stream endpoint, its event format, coalescing, heartbeat, the no-backlog rule, CORS, limits, overflow and shutdown.
- `activity-stream-fan-out`: how changed bots travel from the ingester to every replica through `LISTEN`/`NOTIFY`, the dedicated listener connection, and what happens when that connection is lost.

### Modified Capabilities

- `bot-event-ingestion`: the poll interval requirement changes its default (5 seconds instead of 30), its minimum (2 seconds instead of 5) and gains a maximum (60 seconds). The `add-stats-api` spec is not yet archived, so this is a `MODIFIED` delta against the requirement as it stands in that change.

## Impact

- Affected capabilities: `bot-activity-stream` (new), `activity-stream-fan-out` (new), `bot-event-ingestion` (one modified requirement).
- Affected code (code pull request only): `internal/activity` (broker, subscriber, limiter), `internal/api` (handler, CORS and limit checks), `internal/ingest` (notify inside the batch transaction), `internal/config` (four new variables and the changed interval bounds), tests in the same packages, and one integration test with the build tag `integration`.
- No schema change. `pg_notify` needs no table. The listener needs one extra PostgreSQL connection per replica.
- Load: a batch of 100 changed bots costs one query on each replica. Streams cost one goroutine and one bounded buffer each.
- Unchanged: `GET /v1/stats`, `GET /v1/bots`, `GET /v1/bots/{ip}`, `GET /v1/activity` and their response shapes. The bot-view cache is not used by the stream; the stream reads current rows.
- Dependency, Kubernetes-FLUX: the tunnel Ingress already routes the prefix `/v1/activity`, which covers `/v1/activity/stream`. The Deployment sets `STRIX_INGEST_INTERVAL` explicitly to `5s` and a `terminationGracePeriodSeconds` of at least 15 seconds. Whether `cloudflared` passes `text/event-stream` through without buffering is verified on the live tunnel, not assumed (task group 8).
- Dependency, launchpad `add-threat-grouping`: the page consumes the stream and falls back to polling `GET /v1/bots`. `EventSource` does not retry after an HTTP error such as `429` or `503`, so the page must handle the error event itself.

## Out of Scope

- WebSocket and bidirectional messages. SSE was chosen by the maintainer.
- Replay of missed events. `Last-Event-ID` is ignored; clients refetch `GET /v1/bots`.
- Authentication, API keys or per-user filters. The stream is public, as the other endpoints are.
- A Prometheus gauge of open streams. The service exports no metrics today; adding a metrics endpoint is a separate change.
- Streaming of statistics, the activity list or bot detail. Only the bot list item is streamed.
- Changes to the Loki query, retention or the 10-second query end offset. Changing the offset would shorten latency and needs its own decision (see `design.md`, open question).
- The Flux route and the website. Both are separate pull requests in other repositories.
