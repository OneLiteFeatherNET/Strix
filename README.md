# Strix

Strix is the public API behind the OneLiteFeather honeypot statistics. It reads aggregated counters
from Mimir and per-event records from Loki, keeps the bot history for 365 days in PostgreSQL, and
serves JSON for the website. It returns no HTML; text sent by bots is returned as plain JSON strings.

## Endpoints

| Method and path | Purpose |
|---|---|
| `GET /v1/stats?range=24h\|7d\|30d` | Totals, a time series and top lists. Default `7d`. |
| `GET /v1/bots` | Bot list. Filters `sort`, `stage`, `country`, `q`, `asn`, `protocol`, `brand`, `username`, `server`; keyset pagination with `limit` and `cursor`. |
| `GET /v1/groups?by=asn\|country\|protocol` | Bots grouped by network, country or protocol version, with `sort` `bots`, `sessions` or `last_seen` and `limit` 1 to 100. Default `bots`, `50`. |
| `GET /v1/bots/{ip}` | One bot with its 20 most recent sessions and their events. |
| `GET /v1/activity` | The newest sessions across all bots. `limit` 1 to 100, default 50. |
| `GET /v1/activity/stream` | Server-Sent Events, one `bot` event per changed bot with the item of `GET /v1/bots`. Heartbeat `: ping` every 25 s. |
| `GET /healthz` | Liveness. |
| `GET /readyz` | Readiness: configuration valid and migrations applied. |

Statistics are cached for five minutes per range, bot views for 60 seconds. Errors are JSON
`{"error": "..."}` and are never cached.

The activity stream sends at most one event per bot per second and is not cached. It sends no
backlog: load `GET /v1/bots` first and again after each reconnect. A stream answers `429` with
`Retry-After: 30` over its limits, and `503` during shutdown.

## Configuration

Configuration comes only from environment variables.

| Variable | Default | Notes |
|---|---|---|
| `STRIX_LISTEN` | `:8080` | HTTP listen address. |
| `STRIX_MIMIR_URL` | required | Prometheus API base, for example `http://mimir-gateway.grafana.svc.cluster.local/prometheus`. |
| `STRIX_LOKI_URL` | required | Loki base, for example `http://loki-gateway.grafana.svc.cluster.local`. |
| `STRIX_DATABASE_URL` | required | PostgreSQL URL. A secret: it is never logged. |
| `STRIX_JOB` | `lanius` | Loki stream and Mimir `job` label. |
| `STRIX_INGEST_INTERVAL` | `5s` | Poll interval, from `2s` to `60s`. |
| `STRIX_ALLOWED_ORIGINS` | empty | Comma-separated browser origins allowed by CORS. |
| `STRIX_STREAM_MAX` | `500` | Activity streams open per replica. |
| `STRIX_STREAM_MAX_PER_IP` | `4` | Activity streams open per client address. |
| `STRIX_TRUSTED_PROXIES` | loopback and private ranges | Comma-separated CIDRs. `CF-Connecting-IP` names the client only when the TCP peer is in one of them. |
| `STRIX_LINK_CAPACITY_BPS` | `1000000000` | Link capacity reported as `linkCapacityBitsPerSecond`. |
| `STRIX_OPNSENSE_URL` | empty | HTTPS base URL of the firewall alias utility. Empty disables the rate-limit integration. Must not contain user information. |
| `STRIX_OPNSENSE_API_KEY` | required when the URL is set | API key of the firewall user. A secret: never logged. |
| `STRIX_OPNSENSE_API_SECRET` | required when the URL is set | API secret of the firewall user. A secret: never logged. |
| `STRIX_OPNSENSE_CA_FILE` | empty | PEM file with the CA of the firewall. Empty uses the system trust store. |
| `STRIX_OPNSENSE_INSECURE_SKIP_VERIFY` | `false` | `true` skips the certificate check and logs a warning at startup. |
| `STRIX_OPNSENSE_ALIAS` | `lanius_abuse` | The firewall alias that holds the rate-limited sources. |
| `STRIX_OPNSENSE_POLL_INTERVAL` | `60s` | Poll interval of the alias, at least `10s`. |
| `STRIX_BAN_SCHEDULE` | `1h,6h,24h,168h,720h` | Ban lengths per offense number; the last one applies to every later offense. |
| `STRIX_BAN_LOOKBACK` | `720h` | Window in which earlier offenses raise the offense number. |

An invalid value stops the start and the log names the variable.

## Operations

Ingestion copies events from Loki into PostgreSQL in one transaction per page, with a persisted
cursor. Only one replica ingests at a time (PostgreSQL advisory lock); every replica serves the API.

Each batch notifies the bots it changed on the PostgreSQL channel `strix_bots` inside its transaction.
Every replica holds one `LISTEN` connection (outside the pool, so the session pooler must keep the
session) and pushes the changed bots to its open activity streams. A lost connection closes the
streams of that replica; the browsers reconnect and reload the list.

Latency from a honeypot event to the activity stream is about 10 to 20 seconds: the log pipeline's
ingestion lag, plus the 10-second query end offset that keeps late lines out of the forward cursor,
plus the poll wait of up to 5 seconds. Lowering the offset would shorten this and needs its own
review of the cursor.

Removing an address is an operator action, not an endpoint:

```sh
strix suppress 203.0.113.7 --reason "removal request"
```

This deletes the address's events, sessions and bot row, and keeps the address out of every later
write. The reason is stored and never printed.

Rate-limited sources are banned on the firewall by the service itself. A ban is added to the alias
with the escalating schedule above; the operator can end or start one by hand (both need the firewall
configuration):

```sh
strix unban 203.0.113.7
strix ban 203.0.113.7 --duration 24h
```

`unban` removes the entry and keeps the offense history with the release marked `manual`. `ban`
records a new offense whose ban lasts the given duration.

## Development

```sh
gofmt -l .
go vet ./...
go test ./...                                   # unit tests, no database
go test -tags integration -p 1 ./...            # PostgreSQL through Testcontainers (needs a Docker API)
docker build -t onelitefeather/strix .
```

The integration tests start `postgres:17-alpine` with Testcontainers. The shared store contract in
`internal/store/storetest` runs against both the in-memory store and PostgreSQL.

The image is a static binary on distroless, running as a non-root user.
