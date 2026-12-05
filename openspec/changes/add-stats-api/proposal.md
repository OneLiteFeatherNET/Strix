## Why

The honeypot Lanius (change `add-honeypot-server`) measures automated traffic against Minecraft servers, but its raw data lives in the internal metrics and log stores. Visitors of onelitefeather.net cannot see it, and the website cannot show it without the same stores being reachable from the internet.

BLUF: this change adds **Strix**, a small read-only service that queries the metrics store (Mimir) and the event store (Loki) and serves one aggregated JSON document for the website. The document contains totals, a time series, and five top lists. It never contains an IP address, a username or raw text, so the public page cannot leak what the honeypot records. Results are cached for five minutes, so the website's visitors cannot put load on the stores.

**Commit type and scope:** `feat(api)`. The code pull request is titled `feat(api): serve honeypot statistics for the website`.

## What Changes

- **New repository Strix** (Go). One HTTP service with one public read endpoint for statistics, plus health endpoints for the cluster.
- **Ranges:** 24 hours, 7 days (default) and 30 days. Each range has a fixed time resolution for the series.
- **One response shape:** generation time, range, totals, a time series of status pings and login attempts, and five top lists (countries, client brands, commands, protocol versions, payload kinds).
- **Unique sources:** the number of distinct source addresses, counted internally. Available for 24 hours and 7 days only, because the event store keeps seven days. For 30 days the value is `null`.
- **Five-minute cache per range,** with request collapsing and stale-on-error behaviour. When nothing is cached and the stores are unreachable, the service answers 503.
- **Health:** liveness and readiness, where readiness means a valid configuration.
- **Browser access:** responses carry a short public cache header, and cross-origin access is limited to the OLF website's origins.

## Capabilities

### New Capabilities

- `honeypot-stats-api`: the public statistics endpoint, its ranges, response content, totals, top lists and privacy rules.
- `stats-caching`: how long results live, how concurrent requests share one backend query, and what visitors see when the backends fail.
- `service-health`: liveness, readiness and configuration validation as operators experience them.

### Modified Capabilities

- None. This is a new repository.

## Impact

- **Repository:** new `Strix` repository. No existing repository changes here.
- **Deployment:** out of scope here. The Kubernetes-FLUX change `add-minecraft-honeypot` deploys the service and its public route (dependency: that change, see below).
- **Consumers:** the website page of change `add-threat-landscape-page` in `launchpad`. Until that page ships, nothing consumes the endpoint.
- **Data protection:** the response is aggregated. The only per-source value is a count. Addresses and names remain in the internal stores, and the internal retention rules (seven days for event records, 365 days for counters) apply unchanged.

## Out of scope

- Any write path: Strix never stores or changes honeypot data.
- Authentication for the public endpoint. The data is public by design.
- Historical data beyond 30 days and any per-day or per-country drill-down below the published lists.
- Real-time updates. Five-minute freshness is the contract.
- The honeypot itself (`add-honeypot-server`) and the deployment (`add-minecraft-honeypot`).

## Dependencies

- **Lanius:** the metric and event names in the telemetry contract must exist before the service returns non-empty data. Strix returns zeros, not errors, for a range without data.
- **Kubernetes-FLUX (`add-minecraft-honeypot`):** deploys Strix next to Mimir and Loki and exposes it over HTTPS.
- **launchpad (`add-threat-landscape-page`):** consumes the endpoint; the page needs one to two weeks of data before it ships.

## Open questions

- Should the 30-day `uniqueSources` value be computed from a rolling seven-day window and labelled as such instead of `null`? This proposal keeps `null` to avoid a misleading number.
- Which exact origins are on the CORS allowlist (production site only, or also preview deployments)? Decided in design.
