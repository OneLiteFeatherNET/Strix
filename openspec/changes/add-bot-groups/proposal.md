## Why

The website shows the threat landscape of the honeypot: which bots knock on the Minecraft servers and where they come from. Today Strix offers only one list of bots, one row per source address (`GET /v1/bots`). A visitor who wants to know which networks or countries send most of the traffic has to page through every bot and add them up in the browser. That costs many requests for every visitor, and the totals are only as complete as the pages that were read.

BLUF: this change adds `GET /v1/groups`, which answers that question in one request. It groups the stored bots by autonomous system (`by=asn`) or by country (`by=country`) and returns, per group, the number of bots and sessions, the first and last time seen and the furthest stage reached. A group can then be opened by filtering the bot list with the new `asn` parameter of `GET /v1/bots`. No address, username or bot text appears in the group response. Suppressed addresses never count.

**Commit type and scope:** `feat(api)`. The code pull request is titled `feat(api): add the bot groups endpoint`.

## What Changes

- **New endpoint `GET /v1/groups`** with the required parameter `by` (`asn`, `country` or `protocol`), `sort` (`bots`, `sessions` or `last_seen`, default `bots`, always descending, ties broken by key ascending) and `limit` (1 to 100, default 50). Any other value answers 400 with the JSON error body that the other endpoints use.
- **Response:** `generatedAt`, `by` and `items`. Each item has `key`, `asn`, `asOrg`, `country`, `bots`, `sessions`, `firstSeen`, `lastSeen` and `maxStage`. Bots without an ASN or without a country are counted in the group with the key `unknown`.
- **Filters on the bot list:** `GET /v1/bots` accepts `asn=<positive integer>`, which drills down from a group to its bots, and four Shodan-style filters over the sessions of a bot: `protocol` (protocol version), `brand` (client brand), `username` (username sent, case-insensitive) and `server` (server address typed, case-insensitive). All combine with `stage`, `country`, `q`, `sort` and `cursor`. Invalid or repeated values answer 400.
- **Version facet:** `by=protocol` groups the sessions by protocol version. A bot counts in every version it used.
- **Group item:** each item gains `protocolVersion`, `null` except for `by=protocol`.
- **Caching and headers** as for the other list endpoints: an in-process cache of 60 seconds per distinct query, concurrent requests for the same query share one computation, stale results are served when a refresh fails and 503 is answered when nothing is known, `Cache-Control: public, max-age=60` on success, CORS only from the configured allowlist.
- **No schema change by default.** The group query reads the existing `bots` and `suppressed_ips` tables. An index is added only when the query plans shown in `design.md` miss the response time target (see the design for the candidate indexes).

## Impact

- Affected capabilities: `honeypot-stats-api` (new requirements, one modified requirement for the bot-list filters and one for the cacheable responses) and `stats-caching` (the bot-view cache also serves group results).
  The `MODIFIED` deltas refer to requirements of `add-stats-api`; they can be archived only after `add-stats-api` is archived, because `openspec/specs/` is still empty on `main`.
- Affected code (code pull request only): `internal/store` (group query and `asn` filter), `internal/api` (the new handler, query validation, cache key), tests in the same packages.
- No change to ingestion, retention, the Loki or Mimir clients, or the existing response shapes of `/v1/stats`, `/v1/bots/{ip}` and `/v1/activity`.
- Dependency outbound to Kubernetes-FLUX: the path prefix `/v1/groups` must be routed through the Cloudflare Tunnel Ingress. This is done in a separate Flux pull request after the Strix release that contains this change. It is not part of this change's code pull request.
- Dependency inbound to the website (`add-threat-landscape-page` in Launchpad): the website reads `GET /v1/groups` and links from a group to `GET /v1/bots?asn=`. The response contract below is what the website relies on.

## Out of Scope

- Authentication or API keys. Every endpoint stays public, as in `add-stats-api`.
- Any data beyond the stored bot events: no per-group time series, no per-group top lists of usernames or commands, no geographic coordinates.
- A detail endpoint for a single group (`/v1/groups/{key}`). The drill-down uses `GET /v1/bots?asn=`.
- Pagination of groups with a cursor. `limit` is the only page size; a group list never exceeds 100 items.
- Groups by any key other than ASN and country, for example by organisation name or by protocol version.
- Changes to the Mimir statistics (`/v1/stats`). Group figures come from the stored bots, not from Mimir.
- The Flux route and the website. Both are separate pull requests in other repositories.
