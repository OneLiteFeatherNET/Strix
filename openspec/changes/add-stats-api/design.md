## Context

The Lanius honeypot (change `add-honeypot-server`) writes two kinds of telemetry through Grafana Alloy: aggregate counters in Mimir (365 days retention) and one log record per event in Loki (7 days retention). Launchpad needs those figures as one small public JSON document. Strix is that document's producer: a stateless Go service that queries Mimir and Loki, shapes the result, caches it briefly and serves it.

The repository `Strix` currently holds only the Apache-2.0 `LICENSE`.

Facts that shape the design, checked on the live cluster and in the repository (2026-12-05):

- Mimir gateway: `mimir-gateway.grafana.svc.cluster.local`, port 80, Prometheus API under `/prometheus`. Multitenancy is off.
- Loki gateway: `loki-gateway.grafana.svc.cluster.local`, port 80, API under `/loki`. `auth_enabled: false`, so no tenant header.
- Retention: Mimir `compactor_blocks_retention_period: 365d`; Loki `retention_period: 168h`.
- Loki has no `max_query_series` override, so the default of 500 applies to any query that returns many series.
- Alloy `otelcol.exporter.prometheus` maps `service.name` to the `job` label and `service.instance.id` to `instance` (Context7, Grafana Alloy docs). `add_metric_suffixes` defaults to true, which adds type and unit suffixes; the `_total` suffix of a monotonic counter is the OTLP-to-Prometheus rule and is confirmed by the synthetic check (Kubernetes-FLUX task 1.3).
- Alloy `otelcol.exporter.loki` does not turn log attributes into Loki labels by default; it needs the hint attributes `loki.resource.labels` and `loki.attribute.labels` (Context7). The Loki line format and the default stream labels are not confirmed by the documentation that was available, so the LogQL in this design is provisional until the synthetic check in Kubernetes-FLUX `add-minecraft-honeypot` task 1.3 has confirmed them.

## Goals / Non-Goals

**Goals**

- `GET /v1/stats?range=24h|7d|30d` returns the document in the contract below, for the website to render.
- Only aggregates leave the service. No IP address, username, chat text or ASN is ever in a response.
- Backend trouble does not reach the website as an error when a last good answer exists, and the answer stays correct after a restart or a deploy.
- Go standard library only, so the attack surface and the dependency tree stay small.

**Non-Goals**

- Storage: no database, no files, no persistence across restarts.
- Authentication: the document is public by design. Access control, if ever needed, is an Ingress decision.
- Real-time data: the response is at most five minutes old, plus the backend lag.
- Alerting, dashboards or a Grafana datasource for humans.

## Response contract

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
- `uniqueSources` comes from Loki. It is `null` for `30d`, because Loki keeps 7 days, and `null` when the Loki query fails (the other fields are still served).
- `generatedAt` is the time of the backend fetch in UTC, to the second.
- Error bodies are JSON: `{"error": "<text>"}`. `400` for an invalid range, `405` for other methods, `503` only when there is no last good value.

## Decisions

### 1. Read Mimir and Loki; do not keep a database

**Context and problem:** the figures can be computed from the data the honeypot already writes. A second store would duplicate retention and add a write path to keep consistent.

**Decision drivers:**

- No new persistent component to operate, back up or migrate.
- The backends already hold the data with the retention the maintainer chose.
- The service must be restartable at any time without losing anything.

**Considered options:**

- **A. Query Mimir and Loki on demand, cache in memory.** Chosen.
- **B. Own database (for example the CloudNativePG cluster already in `feather-core`).** A job would aggregate the data into tables. It adds a writer, a schedule, a schema and a backup, and it repeats what Mimir already does.
- **C. Grafana datasource proxy.** It would tie the public API to Grafana's permission model and to the Grafana API surface.

**Decision:** A.

**Consequences:** Strix depends on Mimir and Loki being available. Its answers are as fresh as the backends and can be stale when they are down (decision 3). Loki's query limits apply to `uniqueSources` (decision 4).

### 2. Queries and series shape

**Context and problem:** each figure is a PromQL or LogQL expression over a window. The queries must return the same numbers as the labels of the honeypot's telemetry contract.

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
| `totals.uniqueSources` (Loki, `24h` and `7d` only) | `count(sum by (client_address) (count_over_time({service_name="lanius"} \| json \| lanius_event="handshake" [R])))` |

Notes:

- `increase()` extrapolates and returns floats; the response rounds them.
- Mimir sums the series of all replicas, so a rolling update does not split a figure.
- Start-timestamp ingestion is off in Alloy. `increase()` therefore does not count the first value of a new series. The effect is one sample per series and is accepted; it is written into the statistics notes on the website.
- The Loki selector and the `json` field names are provisional. Kubernetes-FLUX `add-minecraft-honeypot` task 1.3 sends one synthetic record through `alloy-receiver` and records the real line and labels. The LogQL constants are changed to match before this change is released.
- The Loki `count(sum by (client_address) …)` query creates one series per address. The repository sets no `max_query_series` override for Loki, so Loki's default limit applies (500 series at the time of writing); the query would then fail on any real week of traffic. This is why `uniqueSources` may be `null` (decision 4).

### 3. Caching: in-process, per range, with stale-on-error

**Context and problem:** a browser visit or an edge cache miss must not run eleven backend queries each time. Several concurrent requests must share one backend round, and a backend outage must not produce a request storm.

**Decision drivers:** the five-minute freshness contract; no shared cache store; predictable load on Mimir and Loki; a clock that tests can control.

**Considered options:**

- **A. In-process cache per range, TTL 5 minutes, singleflight collapse, stale value on error, 30-second backoff after a failed fetch.** Chosen.
- **B. Cloudflare cache in front of Strix only.** It helps browsers but does not protect the backends against concurrent misses, and it does not serve stale values during an outage.
- **C. Background refresher.** It keeps data always warm, but it runs queries that nobody asked for and needs a shutdown story.

**Decision:** A. The entry for a range is refreshed on the first request after its TTL. Concurrent requests wait for the same fetch. A failed fetch is retried no sooner than 30 seconds later; meanwhile the last good value is served, or `503` if there is none. Stale values keep their `generatedAt`, so the age is visible.

**Consequences:** each replica has its own cache; two replicas can show slightly different `generatedAt` values. This is acceptable for public aggregates.

### 4. `uniqueSources` is best effort

**Context and problem:** the number of distinct addresses is the only figure that needs a LogQL query over a whole range, and Loki's default series limit makes that query fragile.

**Options:**

- **A. Best-effort LogQL query; `null` on any Loki error or for `30d`.** Chosen for the first release.
- **B. Drop the field.** Simplest, but the figure is the most intuitive one for the website.
- **C. Estimate in the honeypot.** Lanius keeps a HyperLogLog per day and exports an estimate gauge. It needs a merge across replicas and changes the telemetry contract.

**Decision:** A now. The measurement in Kubernetes-FLUX task 1.4 decides whether B or C follows. Raising the Loki series limit for this query is a cluster decision and is not assumed.

**Consequences:** `uniqueSources` can be `null` on the website. The website must render `null` as "not available", not as zero.

### 5. Public route: Cloudflare Tunnel Ingress

**Context and problem:** Launchpad runs on Cloudflare Workers and the browser calls the API, so the endpoint needs a public HTTPS hostname.

**Options:**

- **A. Ingress with `ingressClassName: cloudflare-tunnel`, host `api-lanius.onelitefeather.net`, path `/v1/stats` only.** Chosen. It is the pattern of `menura`, `blackhole` and the OTLP intake. The tunnel controller creates the DNS record and the tunnel route.
- **B. Envoy Gateway HTTPRoute behind the Helsinki reverse proxy.** The public path would run through the reverse proxy on the Helsinki side (65.108.236.147), which is not managed by GitOps.
- **C. Cloudflare Access in front.** Not appropriate for public aggregate data, and the website could not call it.

**Decision:** A. Only `/v1/stats` is published; `/healthz` and `/readyz` stay inside the cluster.

**Consequences:** the tunnel connectors run in fr01, close to Strix and the backends. The NetworkPolicy must admit the connector pods (Kubernetes-FLUX).

### 6. CORS allowlist

**Context and problem:** Launchpad's browser code calls the endpoint from the website origin. The data is public, so the question is only which browser origins may read it.

**Decision:** `STRIX_ALLOWED_ORIGINS` is a comma-separated list. An origin in the list receives `Access-Control-Allow-Origin` with that origin, and every response carries `Vary: Origin`. Other origins still receive the document, but without the header, so browsers refuse to read it. A simple `GET` needs no preflight; `OPTIONS` returns `405`.

**Consequences:** a new frontend origin, for example a preview deployment, needs a configuration change.

### 7. Go standard library only

**Decision drivers:** one endpoint, two HTTP clients, no database; a small image and a short dependency list that the team can review. The Go version follows grus (`go 1.26`, `golang:1.26.11-alpine` builder, `gcr.io/distroless/static-debian12:nonroot` runtime, UID 65532).

**Considered options:** a router framework (for example Chi) or an OpenAPI generator. Both add dependencies for a single route.

**Decision:** standard library `net/http` with the Go 1.22 method and path patterns, `encoding/json`, `log/slog`, `context`, and `time`.

## Configuration

Environment variables only: `STRIX_LISTEN` (default `:8080`), `STRIX_MIMIR_URL` (required, for example `http://mimir-gateway.grafana.svc.cluster.local/prometheus`), `STRIX_LOKI_URL` (required, for example `http://loki-gateway.grafana.svc.cluster.local`), `STRIX_JOB` (default `lanius`), `STRIX_ALLOWED_ORIGINS` (optional). An invalid value stops the start with a message that names the variable.

## Operations

- Probes: `GET /healthz` answers while the process runs; `GET /readyz` answers once the configuration is valid and the handler is wired.
- Logs: structured JSON through `log/slog`. No access log with client addresses. Backend failures are logged with the name of the figure that failed (for example `totals.handshakes`), never with client data, because the service holds none.
- Shutdown: a termination signal stops accepting connections and lets in-flight requests finish within ten seconds.

## Risks / Trade-offs

- **Stale or missing data.** A Mimir or Loki outage shows the last good answer, which may be hours old. Mitigation: `generatedAt` is in the document; the website shows its age.
- **Loki cost.** The `uniqueSources` query scans 7 days. Mitigation: one query per five minutes per range, best-effort, `null` on error.
- **Query drift.** A rename of a metric or a label in Lanius silently changes a figure to zero. Mitigation: golden tests of the query strings, and a live check in Kubernetes-FLUX.
- **Sensitive data in the document.** The document is public. Mitigation: the response builder only accepts the typed fields listed in the contract; a test asserts that no key outside the contract is produced.

## Migration Plan

1. Merge the proposal (`docs(openspec): propose add-stats-api`).
2. Merge the code pull request `feat(api)`.
3. Release 0.1.0 with release-please; publish the image (Kubernetes-FLUX `add-minecraft-honeypot`, group 2).
4. Deploy in the `lanius` namespace; verify against live Mimir and Loki with the synthetic records, then with the honeypot's data.
5. Launchpad uses the endpoint only after one to two weeks of data (launchpad change `add-threat-landscape-page`).

**Rollback:** the image tag is pinned in Git; revert the Flux change to remove the public route.

## Open Questions

1. `totals.loginAttempts`: the design uses handshakes with `intent="login"`. The contract's `logins` counter counts accepted logins. Confirm that the two are meant to differ.
2. The Loki selector: `{service_name="lanius"}` needs a log hint, which would be a separate change `add-lanius-log-labels` in Kubernetes-FLUX (scope `observability`), while the contract says `job="lanius"`. The synthetic check decides which one is used.
3. `uniqueSources`: keep the best-effort query, raise the Loki series limit for this query, or move to an estimate in Lanius (decision 4). Decided after the measurement in Kubernetes-FLUX task 1.4.
4. Whether the public hostname should be `api-lanius.onelitefeather.net` (the `api-<product>` pattern used by `menura`) or a name that does not expose the product.
