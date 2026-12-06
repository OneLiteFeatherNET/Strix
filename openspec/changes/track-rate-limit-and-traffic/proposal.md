## Why

The honeypot is behind the OPNsense firewall fw01. Its pass rule limits each source address to 30 concurrent connections and 15 new connections per 60 seconds, and an overload rule moves a source that exceeds the limit into the table `lanius_abuse` and blocks it from then on. Sources in that table never reach Lanius, so neither the events in Loki nor the bot profiles in Strix show them. Today nobody can see which bots were rate-limited, since when, or how much data the honeypot exchanged with them. Visitors of onelitefeather.net see the bots that reached the honeypot, but not the ones it had to stop.

BLUF: this change makes Strix read the firewall's table and record when each source entered and left it, and it adds the bytes each session exchanged with the honeypot. The public bot views show whether a bot is rate-limited right now, since when, and its traffic totals. `/v1/stats` shows how many sources are rate-limited, the traffic totals of the range and the peak bit rate, so that the site can show when the link is saturated. The traffic figures are estimates: they count payload bytes that Lanius sent and received, not TCP/IP overhead, and not traffic that the firewall dropped before it reached Lanius.

**Commit type and scope:** `feat(api)`. The code pull request is titled `feat(api): show rate-limited sources and traffic per bot`.

## What Changes

- **Rate-limited sources (new):** Strix polls the OPNsense API for the contents of the alias `lanius_abuse` every 60 seconds, on the replica that holds the ingestion lock only. It diffs the result against the stored history and records, per source address, when it first entered the table, when it was last seen in it, and when it left. The feature is off unless an OPNsense URL is configured.
- **Traffic per session (new):** the `disconnect` record of Lanius carries `lanius.bytes_in` and `lanius.bytes_out` (change `measure-connection-traffic`). Strix stores them per session and adds them to the totals of the bot.
- **Bot views:** `GET /v1/bots` and `GET /v1/bots/{ip}` gain `rateLimited`, `rateLimitedSince`, `bytesIn` and `bytesOut`; sessions gain `bytesIn` and `bytesOut`. `GET /v1/bots` gains the filter `rate_limited=true`.
- **Statistics:** `GET /v1/stats` gains `totals.bytesIn`, `totals.bytesOut`, `rateLimitedSources`, `peakBitsPerSecond` over the requested range and `linkCapacityBitsPerSecond`. The peak comes from Mimir, the other values from PostgreSQL.
- **Operations:** a Kubernetes Secret carries the OPNsense API key and secret. Failed polls are logged and counted in a metric; they never change or break an API response. The metric is served on the internal listener only, next to the health endpoints.

## Capabilities

### New Capabilities

- `rate-limit-sightings`: how Strix reads the rate-limited sources from OPNsense, the history of their entries and exits, the failure behaviour, the metric and the configuration.
- `bot-traffic`: how the bytes of a session are stored, how bot and range totals are formed, and what the figures mean and do not mean.

### Modified Capabilities

- None in the archive. The public contract is extended in the capability `honeypot-stats-api`, which `add-stats-api` introduces and which is not archived yet. The delta uses `ADDED` requirements under that name, as `add-bot-groups` does.

## Impact

- **Repository:** Strix. New migration `0003`, new packages for the OPNsense client and the poller, extended store, API and configuration. No new third-party dependency is expected; the metric is written as Prometheus text by hand (design, decision 5).
- **Deployment (Kubernetes-FLUX, separate change):** a Secret with the API key and secret, the CA certificate of fw01 when it is not publicly trusted, the environment variables, and a NetworkPolicy egress rule from the `lanius` namespace to the fw01 API. The public route stays unchanged: `/metrics` is not routed.
- **Operator step (manual):** a read-only OPNsense API user with its key and secret. The design names the privilege question that must be settled first.
- **Lanius:** depends on `measure-connection-traffic`, which adds the `disconnect` attributes and the counter `lanius_bytes_total{direction}`. Until it is deployed, sessions have no bytes and the traffic fields are `null`, and the peak is `null`. The rate-limit part does not depend on Lanius.
- **Consumers:** the website (`add-threat-landscape-page` in `launchpad`) shows the rate-limit state, the traffic totals and the saturation indicator.
- **Data protection:** the history stores source addresses of rate-limited sources, the same kind of data as the bot profiles. It rests on the same legitimate-interest basis (Art. 6(1)(f) GDPR, IT security research) and follows the same 365-day retention. Suppression covers it: a suppressed address gets no history rows, and suppressing one deletes its existing ones.

## Out of scope

- Writing to fw01: Strix never adds, removes or flushes an alias entry, and it never changes a firewall rule.
- Exact traffic accounting: the figures do not include TCP/IP headers, retransmissions or traffic dropped by the firewall, and sessions that never sent a disconnect record count as zero bytes.
- Per-source traffic in Mimir. Mimir stays free of address labels.
- Listing rate-limited sources that never reached Lanius. They are counted in `rateLimitedSources` but not listed as bots (design, open question 5).
- A public removal endpoint and any authentication of the public endpoints.
- Changes to the firewall rules or their limits.

## Dependencies

- **Lanius, change `measure-connection-traffic`:** the `disconnect` attributes `lanius.bytes_in` and `lanius.bytes_out` and the counter `lanius_bytes_total{direction}`. The names are the contract; Strix reads them as numbers or numeric strings.
- **OPNsense:** the alias API endpoint `GET /api/firewall/alias_util/list/{alias}` with an API key and secret (design, "Verified facts").
- **Kubernetes-FLUX:** the Secret, the environment, the NetworkPolicy and the Mimir access that the peak query needs.
- **Launchpad (`add-threat-landscape-page`):** consumes the new fields. The contract is in `design.md` and in the `honeypot-stats-api` delta.
