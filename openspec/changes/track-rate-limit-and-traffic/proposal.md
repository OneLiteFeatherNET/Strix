## Why

The honeypot is behind the OPNsense firewall fw01. Its pass rule limits each source address to 30 concurrent connections and 15 new connections per 60 seconds. An overload rule moves a source that exceeds the limit into the table `lanius_abuse`, and a block rule drops it from then on. pf adds sources automatically, but nothing ever removes them: a source that was limited once stays blocked for good. Sources in that table never reach Lanius, so neither the events in Loki nor the bot profiles in Strix show them. Today nobody can see which bots were rate-limited, since when, how often, or how much data the honeypot exchanged with them.

BLUF: this change makes Strix the owner of the rate-limit state. Strix reads the firewall table, records every offense in its PostgreSQL database, and bans the source for a duration that grows with each offense in a 30-day window (fail2ban-style: 1 hour, 6 hours, 24 hours, 7 days, then 30 days). When a ban expires, Strix removes the source from the table through the OPNsense API. The public API never asks the firewall: it answers from PostgreSQL. Bot views show whether a bot is banned right now, since when, until when and how often it was limited, and the bot views and statistics also show the traffic totals that the honeypot exchanged with the bots. The traffic figures are estimates: they count payload bytes that Lanius sent and received, not TCP/IP overhead, and not traffic that the firewall dropped before it reached Lanius.

**Commit type and scope:** `feat(api)`. The code pull request is titled `feat(api): manage escalating rate-limit bans and show traffic per bot`.

## What Changes

- **Detection stays in pf.** Strix polls the OPNsense API for the contents of the alias `lanius_abuse` every 60 seconds, on the replica that holds the ingestion lock only. An address in the table without an active ban in Strix's database is a new offense. Strix records the offense with `detected_at`, `offense_number` and `ban_until`.
- **Escalating bans (new):** the ban length follows the offense number: 1 hour for the first offense, 6 hours for the second, 24 hours for the third, 7 days for the fourth, and 30 days for the fifth and every later one. The schedule is configurable. Only offenses within a 30-day lookback window count; an address that stays clean for that long starts again at 1 hour.
- **Expiry and removal (new):** when a ban expires, Strix removes the address from the table through the OPNsense API and records `released_at`. The database is the source of truth. If the API is unreachable, the address stays in the table and the ban lasts longer (fail closed); this is logged and counted.
- **Manual override (new):** `strix unban <ip>` removes an address from the table and records `released_at`; the history stays. `strix ban <ip> --duration <d>` records a manual ban. Its firewall step needs the OPNsense `add` action, which is outside the key scope the maintainer set; see design, decision 6 and open question 9. Suppressed addresses are not excluded from enforcement.
- **Traffic per session (new):** the `disconnect` record of Lanius carries `lanius.bytes_in` and `lanius.bytes_out` (change `measure-connection-traffic`). Strix stores them per session and adds them to the totals of the bot.
- **Bot views:** `GET /v1/bots` and `GET /v1/bots/{ip}` gain `rateLimited`, `rateLimitedSince`, `rateLimitedUntil`, `rateLimitOffenses`, `bytesIn` and `bytesOut`; sessions gain `bytesIn` and `bytesOut`. `GET /v1/bots` gains the filter `rate_limited=true`.
- **Statistics:** `GET /v1/stats` gains `totals.bytesIn`, `totals.bytesOut`, `rateLimitedSources`, `peakBitsPerSecond` over the requested range and `linkCapacityBitsPerSecond`. The peak comes from Mimir, the other values from PostgreSQL. No public response reads the firewall.
- **Operations:** a Kubernetes Secret carries the OPNsense API key and secret. Failed polls and failed removals are logged and counted in a metric; they never break an API response. The metric is served on the internal listener only, next to the health endpoints.

## Capabilities

### New Capabilities

- `rate-limit-bans`: how Strix reads the rate-limited sources from OPNsense, how it records offenses and escalates the ban length, how it removes expired bans, the manual overrides, the failure behaviour, the metric and the configuration.
- `bot-traffic`: how the bytes of a session are stored, how bot and range totals are formed, and what the figures mean and do not mean.

### Modified Capabilities

- None in the archive. The public contract is extended in the capability `honeypot-stats-api`, which `add-stats-api` introduces and which is not archived yet. The delta uses `ADDED` requirements under that name, as `add-bot-groups` does.

## Impact

- **Repository:** Strix. New migration `0003`, new packages for the OPNsense client, the ban reconciler and the escalation schedule, a `ban`/`unban` subcommand, extended store, API and configuration. No new third-party dependency is expected; the metric is written as Prometheus text by hand (design, decision 8).
- **Firewall (fw01, operator step):** a dedicated OPNsense API user whose key may only list and delete entries of the alias `lanius_abuse`. OPNsense grants API access per privilege, and the verified code shows that the delete action is an ordinary POST on the alias utility. Whether a privilege can be limited to this one alias is an open question (design, open question 2); if it cannot, the key can also change other aliases, which is a documented risk.
- **Deployment (Kubernetes-FLUX, separate change):** a Secret with the API key and secret, the CA certificate of fw01 when it is not publicly trusted, the environment variables, and a NetworkPolicy egress rule from the `lanius` namespace to exactly one destination: `https://10.200.2.1:443` (the fw01 API). Flux owns the egress rule; Strix contacts nothing else. The public route stays unchanged: `/metrics` is not routed.
- **Lanius:** depends on `measure-connection-traffic` for the bytes only. The rate-limit part does not depend on Lanius. Until the bytes are deployed, sessions have no bytes and the traffic fields are `null`, and the peak is `null`.
- **Consumers:** the website (`add-threat-landscape-page` in `launchpad`) shows the ban state, the offense count, the traffic totals and the saturation indicator.
- **Data protection:** the history stores source addresses of rate-limited sources, the same kind of data as the bot profiles. It rests on the same legitimate-interest basis (Art. 6(1)(f) GDPR, IT security research) and follows the same 365-day retention. Suppression no longer deletes ban records, because a ban that is still active is still enforced by the firewall and Strix must keep the record that enforces it. Suppression hides the address from public output and from the counts (design, decision 4; open question 8).

## Out of scope

- Writing to the firewall beyond the alias entries of `lanius_abuse`: no rule changes, no limit changes, no flush of the table, no other alias.
- Detection outside pf: Strix does not decide that a source is an offender by itself; pf's overload rule does.
- Exact traffic accounting: the figures do not include TCP/IP headers, retransmissions or traffic dropped by the firewall, and sessions that never sent a disconnect record count as zero bytes.
- Per-source traffic in Mimir. Mimir stays free of address labels.
- Listing rate-limited sources that never reached Lanius. They are counted in `rateLimitedSources` but not listed as bots (design, open question 5).
- A public ban or removal endpoint and any authentication of the public endpoints.
- Re-adding a ban to the table when a filter reload has cleared it: this needs the add action, which the key scope excludes (design, open question 4).

## Dependencies

- **Lanius, change `measure-connection-traffic`:** the `disconnect` attributes `lanius.bytes_in` and `lanius.bytes_out` and the counter `lanius_bytes_total{direction}`. The names are the contract; Strix reads them as numbers or numeric strings.
- **OPNsense:** the alias utility endpoints `GET /api/firewall/alias_util/list/{alias}` and `POST /api/firewall/alias_util/delete/{alias}` (design, "Verified facts").
- **Kubernetes-FLUX:** the Secret, the environment, the NetworkPolicy to fw01 and the Mimir access that the peak query needs.
- **Launchpad (`add-threat-landscape-page`):** consumes the new fields. The contract is in `design.md` and in the `honeypot-stats-api` delta.
