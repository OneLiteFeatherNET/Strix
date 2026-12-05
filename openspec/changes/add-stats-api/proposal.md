## Why

The honeypot Lanius (change `add-honeypot-server`) measures automated traffic against Minecraft servers, but its raw data lives in the internal metrics and log stores. Visitors of onelitefeather.net cannot see it. The maintainer wants the website to show, the way Shodan does, what each bot did and when it was last online: per source address, publicly, with the full address.

BLUF: this change adds **Strix**, a Go service that reads the honeypot's metrics (Mimir) and events (Loki), keeps the per-bot history for 365 days in its own PostgreSQL database, and serves JSON for the website. It offers three views: aggregated statistics for the whole honeypot (`/v1/stats`), a list of bots with address, network, country, first and last seen, and the furthest step each bot reached (`/v1/bots`), and a detail view per bot with the ordered events of its recent sessions (`/v1/bots/{ip}`). A live feed of new sessions is at `/v1/activity`. Passwords are never stored. Text sent by bots is stored and returned as plain strings.

**Commit type and scope:** `feat(api)`. The code pull request is titled `feat(api): serve honeypot statistics and bot profiles`.

## What Changes

- **New repository Strix** (Go). One HTTP service with public read endpoints for statistics, bots, bot detail and the activity feed, plus health endpoints for the cluster.
- **Ingestion:** Strix polls Loki for the honeypot's event records every 30 seconds, from a cursor persisted in PostgreSQL. Events, sessions and bot profiles are written idempotently. Only one replica ingests at a time.
- **Removal:** an operator suppresses an address with `strix suppress <ip> --reason <text>`. The address's stored rows are deleted, it is excluded from the public bot views, and later events from it are skipped. There is no public removal endpoint.
- **Durable store:** PostgreSQL, provisioned as a CloudNativePG cluster by `add-minecraft-honeypot`. Loki keeps seven days of events; the database keeps 365 days of per-bot data and deletes older rows daily.
- **Statistics:** totals, a time series and five top lists, as before, from Mimir. `uniqueSources` now comes from PostgreSQL for all three ranges, so 30 days no longer reports `null`.
- **Bot views:** `/v1/bots` with sorting, filters and keyset pagination; `/v1/bots/{ip}` with the last 20 sessions and their events; `/v1/activity` with the newest sessions across all bots.
- **Ranges:** 24 hours, 7 days (default) and 30 days for statistics, each with a fixed time resolution for the series.
- **Caching:** statistics live five minutes per range; bot lists, bot details and the activity feed live 60 seconds. Concurrent requests share one backend query, and a failed refresh serves the last good value.
- **Health:** liveness, and readiness meaning a valid configuration and a migrated database schema.
- **Browser access:** responses carry a short public cache header, and cross-origin access is limited to the OLF website's origins.

## Capabilities

### New Capabilities

- `honeypot-stats-api`: the public endpoints: statistics, bot list, bot detail and activity feed, with their ranges, filters, pagination, validation and the rules for what is published.
- `bot-event-ingestion`: how events are copied from Loki into PostgreSQL: polling, the persisted cursor, idempotent writes, a single active ingester, recovery after outages and bounded batches.
- `bot-profiles`: the bot, session and event model, the stage a bot reached, first and last seen, usernames, text handling, passwords, the 365-day retention and removal of one address.
- `stats-caching`: how long results live per endpoint, how concurrent requests share one backend query, what visitors see when a backend fails, and the bounds on cached keys.
- `service-health`: liveness, readiness and configuration validation as operators experience them.

### Modified Capabilities

- None. This is a new repository, so all specs are new.

## Impact

- **Repository:** new `Strix` repository. No existing repository changes here.
- **Deployment:** out of scope here. The Kubernetes-FLUX change `add-minecraft-honeypot` deploys the service, the CloudNativePG cluster that holds the database, the database credentials as a secret, and the public route. The route publishes `/v1/stats`, `/v1/bots` and `/v1/activity` only. `/healthz` and `/readyz` stay inside the cluster.
- **Consumers:** the website pages of change `add-threat-landscape-page` in `launchpad`: overview with the activity feed, bot list, and bot detail.
- **Data protection:** the per-bot views publish the source addresses of bots, with network (ASN), organisation and country. Processing rests on legitimate interest (Art. 6(1)(f) GDPR, IT security research); the assessment is documented alongside the website's privacy notice. Events, sessions and bot profiles are kept 365 days and then deleted. Removal requests are handled by suppression: the operator deletes the rows of one address and records it so that it is never written again. Requests are answered through the contact in the privacy notice. Suppression does not reach the Mimir counters, which carry no addresses. Passwords are never stored: Lanius logs only the command name for login commands, and the ingester drops any text on those commands as well. Usernames and text typed by bots are stored truncated and returned as plain strings. They may name real accounts of third parties, which is why removal covers them too.

## Out of scope

- Writes to Lanius, Loki or Mimir. Strix writes only to its own database.
- Authentication for the public endpoints. The data is public by design.
- Aggregated statistics beyond 30 days, and per-bot data beyond 365 days.
- Real-time updates. Ingestion lags by about one minute, and the bot views are cached for 60 seconds.
- A public removal endpoint. Suppression is an operator action.
- The honeypot itself (`add-honeypot-server`), the deployment (`add-minecraft-honeypot`) and the website pages (`add-threat-landscape-page`).

## Dependencies

- **Lanius:** the metric names and the log record shape of the telemetry contract. Every event record carries a `lanius.session_id`, and a `disconnect` record carries `lanius.duration_ms`. Strix returns zeros, not errors, for a statistics range without data.
- **Kubernetes-FLUX (`add-minecraft-honeypot`):** deploys Strix next to Mimir, Loki and the CloudNativePG cluster, supplies the database URL as a secret, and exposes the public route.
- **launchpad (`add-threat-landscape-page`):** consumes the endpoints. The page ships as soon as Strix is live and has at least one day of data.

## Open questions

- Does the legitimate-interest assessment cover publishing chat and command text that bots sent, not only their addresses? The privacy notice depends on the answer.
- Should statistics totals and top lists be filtered for suppressed addresses? Mimir counters carry no address labels, so this needs derivation from PostgreSQL (design, Open Questions 6).
