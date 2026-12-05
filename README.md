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
| `GET /healthz` | Liveness. |
| `GET /readyz` | Readiness: configuration valid and migrations applied. |

Statistics are cached for five minutes per range, bot views for 60 seconds. Errors are JSON
`{"error": "..."}` and are never cached.

## Configuration

Configuration comes only from environment variables.

| Variable | Default | Notes |
|---|---|---|
| `STRIX_LISTEN` | `:8080` | HTTP listen address. |
| `STRIX_MIMIR_URL` | required | Prometheus API base, for example `http://mimir-gateway.grafana.svc.cluster.local/prometheus`. |
| `STRIX_LOKI_URL` | required | Loki base, for example `http://loki-gateway.grafana.svc.cluster.local`. |
| `STRIX_DATABASE_URL` | required | PostgreSQL URL. A secret: it is never logged. |
| `STRIX_JOB` | `lanius` | Loki stream and Mimir `job` label. |
| `STRIX_INGEST_INTERVAL` | `30s` | Poll interval, at least `5s`. |
| `STRIX_ALLOWED_ORIGINS` | empty | Comma-separated browser origins allowed by CORS. |

An invalid value stops the start and the log names the variable.

## Operations

Ingestion copies events from Loki into PostgreSQL in one transaction per page, with a persisted
cursor. Only one replica ingests at a time (PostgreSQL advisory lock); every replica serves the API.

Removing an address is an operator action, not an endpoint:

```sh
strix suppress 203.0.113.7 --reason "removal request"
```

This deletes the address's events, sessions and bot row, and keeps the address out of every later
write. The reason is stored and never printed.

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
