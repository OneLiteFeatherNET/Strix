## Why

Lanius records every login attempt with the name the bot typed and, from a later change, with the UUID the client sent and whether that UUID is the offline-mode UUID of that name. Strix reads the name but drops it when it is empty, so a bot that logged in without a name looks the same as a bot that never tried to log in. Strix does not read the UUID at all. Visitors therefore cannot see which login attempts were made without a name, and cannot tell that two sessions from different addresses presented the same client identity.

BLUF: this change keeps the empty login name as a value of its own, stores the full client UUID and its kind per session, and publishes only the first eight hex characters of the UUID together with the kind. The full UUID never leaves the database. Usernames and client identity are shown on the bot detail, the activity feed and the activity stream, and nowhere else.

**Commit type and scope:** `feat(api)`. The code pull request is titled `feat(api): expose usernames and shortened client uuids of login attempts`.

## What Changes

- **Empty login names are kept.** A login name that Lanius sends as the empty string is stored as `''`, not as NULL. NULL keeps its meaning of "no login attempt in this session". The bot's `usernames` list includes the empty name once, among the 20 most recent distinct names. The API still shows at most five.
- **Client identity is stored per session.** A migration adds two nullable columns to `sessions`: `client_uuid` (the full UUID, canonical lowercase) and `client_uuid_kind` (`offline` or `other`). Existing sessions stay NULL; nothing is backfilled.
- **Ingestion reads the two attributes** `lanius.client_uuid` and `lanius.client_uuid_kind` of every line. A value that is not a UUID, or a kind that is not one of the two names, is dropped and the line is still stored. The value is never logged.
- **Public API shows a shortened identity.** Session items (`recentSessions` in `GET /v1/bots/{ip}`, and the items of `GET /v1/activity`) gain `clientUuid`, the first 8 hex characters of the UUID, or `null`, and `clientUuidKind`, `offline`, `other` or `null`. The `bot` event of `GET /v1/activity/stream` gains the same two fields, taken from the bot's most recent session that carries a UUID.
- **Protocol versions are unchanged.** The stored decimal text of `lanius.protocol_version` already passes unknown versions through unchanged. This change keeps that behaviour and records it as a contract (see `design.md`, decision 6).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `bot-event-ingestion`: login identity attributes are read and stored as sent, with the rules for empty names and malformed UUIDs (new requirement).
- `bot-profiles`: the username rule keeps the empty name (modified requirement); client UUIDs are stored per session (new requirement).
- `honeypot-stats-api`: session items gain `clientUuid` and `clientUuidKind` (modified requirement); the publication rule for the UUID is new.
- `bot-activity-stream`: the `bot` event gains the two identity fields of the bot's most recent session with a UUID (two modified requirements). The capability is defined by the change `add-activity-stream`, which is not yet merged; this delta applies on top of it.

## Impact

- Affected capabilities: as listed above. The `MODIFIED` deltas refer to requirements of `add-stats-api` and `add-activity-stream`; they can be archived only after those changes are archived, because `openspec/specs/` is still empty on `main`.
- Affected code (code pull request only): `internal/ingest` (parsing, new attribute constants, session facts), `internal/store/postgres` (upsert of sessions, read of the session columns, prefix computed in SQL), `internal/store` (session record types), `internal/api` (session item and stream payload), `internal/store/migrate/migrations/0003_client_identity.sql`, and tests in the same packages.
- Dependency inbound from Lanius: the Lanius change that adds the two attributes. Until it is live, every line lacks them and the behaviour is the one of today, except that an empty name is now stored as `''`. Strix can be deployed before Lanius without a visible change in the public API.
- Dependency outbound to the website: it must render an empty username (`""`) as a visible placeholder, and must accept `clientUuid` and `clientUuidKind` as `null`.
- Storage: one 16-byte UUID and a short text per session, kept for the same 365 days as the session.

## Out of Scope

- Authentication, API keys or per-user views. The public API stays public.
- The full UUID in any response, log line or statistics document. Only the eight-character prefix is published.
- Resolving a UUID or a name against Mojang or any other service. Strix does not verify the kind; it stores what Lanius reports.
- Grouping or filtering bots by client UUID (`/v1/bots?clientUuid=`), and any group of the bot groups endpoint by identity.
- Backfilling historic login sessions. Loki keeps seven days and the ingestion cursor has passed them, so earlier empty names stay NULL.
- Filtering the bot list by an empty username. The existing `username` filter accepts 1 to 16 characters and is unchanged.
- The Lanius change itself, the Kubernetes-FLUX rollout and the website. They are separate pull requests in other repositories.
