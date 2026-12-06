## Context

Lanius writes one Loki line per event. Strix reads the line's `attributes` object (see `internal/ingest/contract.go`). For login attempts, Lanius will add two attributes in a separate change: `lanius.client_uuid`, the UUID the client sent in the login handshake (optional), and `lanius.client_uuid_kind`, `offline` when the UUID equals the offline-mode UUID derived from the name, otherwise `other`. The name is `lanius.username` and is already read today.

The current code, read on `origin/main` at `2eeecc6`:

- `internal/ingest/parse.go`: `facts.username` is `nonEmpty(optionalString(attrs, AttrUsername))`. `nonEmpty` turns `""` into nil, so an empty name becomes SQL NULL in `sessions.username`. The same happens to brand, intent and server address, which this change leaves alone.
- `internal/store/postgres/write.go`: `upsertSessionsSQL` sets `username = COALESCE(EXCLUDED.username, sessions.username)`. NULL means "keep the stored value", so an empty name could never be written even if it arrived.
- `internal/store/postgres/maintain.go`: `bots.usernames` is built from `sessions.username IS NOT NULL`. Because of the NULL above, an empty name never reaches the list.
- `lanius.client_uuid` and `lanius.client_uuid_kind` are not referenced anywhere in the code.
- `internal/api/view.go`: session items carry `protocolVersion` as a JSON string (`*string`). `internal/api/query.go` accepts `protocol` filters only for -1 to 100000.

LogQL and PromQL: this change adds no PromQL. The Loki selector `{job="<STRIX_JOB>"}` is unchanged and verified on the live cluster (contract.go). The attribute keys `lanius.username`, `lanius.client_uuid` and `lanius.client_uuid_kind` appear in JSON line bodies, and the two new keys are provisional until the Lanius change is live. No query was run against a live backend for this proposal. Task 8.1 checks the keys on the cluster.

## Goals / Non-Goals

**Goals**

- An empty login name and "no login attempt" are different values in storage and in the API.
- A visitor can see that two sessions from different addresses carried the same client UUID, without learning the UUID.
- The full UUID is stored, so that later decisions can use it without new ingestion, and is never returned.
- The public contract changes by adding two keys and one value rule. Nothing is renamed or removed.

**Non-Goals**

- Verifying the kind against the name, resolving UUIDs, filters or groups by identity, and backfilling history (see the proposal).

## Decisions

### 1. Empty name: stored as `''`, distinct from NULL

Options considered:

- **A. Keep NULL for the empty name (status quo).** No schema change. Rejected: NULL means "no login attempt", so a bot that logged in without a name cannot be told apart from one that did not log in.
- **B. Store `''` for an empty name, NULL for no name (chosen).** The parser keeps `""` when the attribute is a JSON string, and returns nil only when the attribute is absent or not a string. The upsert keeps its COALESCE rule, which still means "keep" for NULL and takes `''` as a value. Within one session the last line that carries the attribute wins, so a later `""` replaces an earlier name. This is the rule the ingester already applies to every other session field, now with `""` counted as present.
- **C. A separate boolean column `username_sent`.** Rejected: two columns to say one thing, and every query would have to combine them.

Consequences: `bots.usernames` (already a `text[]`) receives `''` through the existing `ARRAY(...)` in `recomputeBotsSQL`, once per distinct value, most recent first, capped at 20 as before. No change to the query text is needed beyond the parser. The username filter cannot select `''` because its validation requires one to 16 characters; that stays as it is (proposal, out of scope).

### 2. Storage of the client UUID: full value, per session, nullable

Columns on `sessions`: `client_uuid uuid NULL` and `client_uuid_kind text NULL`, with the checks of the migration below. The full UUID is stored because the requirement asks for it, and because a truncated value cannot be upgraded later if the decision on what to show changes.

Options considered:

- **A. Store the full UUID (chosen).** The database holds the full identifier for the 365-day retention of sessions. The public layer can change its truncation without a migration.
- **B. Store only the eight-character prefix.** Smaller footprint and no full identifier at rest. Rejected by the requirement; it also removes the option to show a longer prefix later.

Consequences: the full UUID is personal-adjacent data in the database for 365 days. Access to the database is the same as for the event data, which already holds addresses. The public API has no route that reads it (decision 3), and a test checks that no response contains it.

### 3. Public form: first eight hex characters, and the kind

The public value is the first group of the UUID, eight lowercase hex characters, for example `1a2b3c4d`. It is computed in SQL (`substr(replace(client_uuid::text, '-', ''), 1, 8)`), so the Go store types never receive the full value. The kind is published unchanged: `offline` or `other`.

Why eight characters and why this is not an identifier:

- The first group is 32 bits. Two different clients collide with probability about 1 in 4.3 billion; among a few thousand bots a collision is unlikely but possible. The value is a hint for "same client identity as another bot", not an identity.
- The full UUID is what a Mojang profile lookup needs. Eight characters cannot be turned back into a full UUID, so the value does not identify an account by itself.
- For `offline`, the UUID is a function of the username, and the username is already public. The prefix adds no information about the name.
- Eight characters are enough to recognise repeat bots across addresses, which is the purpose of the field.

Options considered:

- **A. Eight characters (chosen).** Enough for recognition, not a key to an account.
- **B. Four characters.** Too many collisions to recognise anything across a few thousand bots.
- **C. Hash of the UUID.** Looks opaque, but it is a stable identifier of the same strength, which is the property the truncation is meant to avoid.
- **D. Omit the field.** Rejected by the requirement; it is the feature.

### 4. Parsing rules for the two attributes

- `lanius.client_uuid` is read only when it is a JSON string. A string that matches the eight-four-four-four-twelve hex form (case-insensitive, hyphens required) is stored in lower case. Any other value is dropped: the column stays NULL, and the kind is dropped with it, because a kind without a UUID has no meaning.
- `lanius.client_uuid_kind` is read only when it is exactly `offline` or `other`. Any other value is dropped.
- A dropped value does not skip the line. The event is stored as before. The ingester counts dropped identity values in the cycle log by reason (`invalid_client_uuid`, `invalid_client_uuid_kind`) and never logs the value.
- The UUID and its kind belong to one line and are taken together: a line with a valid UUID sets both (the kind is nil when it is absent or invalid); a line without a valid UUID sets neither. Within one session the last such line wins. This keeps the check constraint of the migration (decision 7) true for every row.

### 5. Shape of the public API

Session items, the activity items and the stream `bot` event gain two keys. The rules are in the spec deltas:

- `clientUuid`: a string of exactly eight lowercase hex characters, or `null`.
- `clientUuidKind`: `offline`, `other`, or `null`. It is `null` whenever `clientUuid` is `null`.

The stream carries the identity of the bot's most recent session that has a UUID (same rule as `lastBrand`, ordered by `started_at` and then `session_id`). This is a judgement: the `bot` event is a bot item without sessions (`add-activity-stream`), and the request asks for the identity on the stream payload. The alternative, adding the fields to every bot list item, would change `GET /v1/bots` and is not asked for. The stream rule is marked for the maintainer in the open questions.

### 6. Protocol versions: current behaviour, unchanged

Verified in the code path (`parse.go` `scalarString`, `write.go` `upsertSessionsSQL`, `view.go` `sessionFields`):

- Stored: `lanius.protocol_version` is written as its decimal text. A JSON number such as `99999`, `-1` or `1000000` is stored as `"99999"`, `"-1"`, `"1000000"`. A JSON string is stored as the string. No range check and no mapping to a name happens at ingestion. A value that is neither a number nor a string is dropped (nil).
- Returned: the session item carries it as a JSON **string**, for example `"protocolVersion": "99999"`, not as a JSON number. Unknown versions are passed through unchanged.
- Grouped: `GET /v1/groups?by=protocol` (add-bot-groups) accepts the canonical decimal form of up to nine digits as a group key with `protocolVersion` as a number; anything else falls into `unknown`.
- Filtered: `GET /v1/bots?protocol=` accepts -1 to 100000 only, so a session with version 99999 is in the list but cannot be filtered for above 100000.

This change does not alter any of it. Requirement 4 of the request says "passed through as their raw number". The session item carries the same digits as a JSON string, which is the contract the website reads today. Changing it to a number would break that contract and is out of scope; the maintainer should confirm that the string form is what is wanted (open question 2).

### 7. Migration

`0003_client_identity.sql`:

```sql
ALTER TABLE sessions
  ADD COLUMN client_uuid      uuid NULL,
  ADD COLUMN client_uuid_kind text NULL
    CHECK (client_uuid_kind IN ('offline', 'other')),
  ADD CONSTRAINT sessions_kind_needs_uuid
    CHECK (client_uuid IS NOT NULL OR client_uuid_kind IS NULL);
```

No default, no index (no query filters on the identity), no backfill. The statement is additive: existing queries keep their columns, and old binaries that do not know the columns keep working during a rolling deploy because they select named columns. The migration runner's advisory lock and version table apply as in `0001`.

### 8. Write path

`upsertSessionsSQL` grows from 11 to 13 unnest parameters (`client_uuid`, `client_uuid_kind`). Each gets `COALESCE(EXCLUDED.x, sessions.x)` and a `IS DISTINCT FROM` clause in the `WHERE` of the upsert, so that a line that only adds identity still counts as a changed session and emits its notification. `mergeSessions` replaces the two fields together when the update carries a UUID, as decision 4 requires. In the upsert, `client_uuid` uses `COALESCE(EXCLUDED.client_uuid, sessions.client_uuid)`; `client_uuid_kind` uses `CASE WHEN EXCLUDED.client_uuid IS NOT NULL THEN EXCLUDED.client_uuid_kind ELSE sessions.client_uuid_kind END`, so the kind always follows the UUID it came with. `username` is changed in the parser only; its SQL is unchanged, because `''` is a non-NULL value that COALESCE already takes.

### 9. Read path and the stream loader

`sessionColumns` in `internal/store/postgres/store.go` gains the prefix expression as a computed column. `BotDetail` and `Activity` read it through `store.SessionView` and `store.ActivityRow`, which carry `ClientUUIDPrefix *string` and `ClientUUIDKind *string`. No store type holds the full UUID. `NewBotLoader` (stream) gets the identity of the latest session with a UUID from one extra lateral join in `BotsByAddress`; no new query is added to the fan-out.

## Public contract (delta)

Session item (bot detail `recentSessions`, activity item, and the fields of the stream `bot` event):

- `clientUuid`: `string` (8 lowercase hex characters) or `null`. Unit: none. Range: `[0-9a-f]{8}`.
- `clientUuidKind`: `string` (`offline` or `other`) or `null`.
- `username`: now `""` for an empty name, `null` when no login attempt in the session carried a name. Existing sessions keep their values.
- No new error body. No other key changes.

`GET /v1/bots` items are unchanged in keys. Their `usernames` may now contain `""`, at most once.

## Risks / Trade-offs

- **Full UUIDs at rest for 365 days.** Mitigated by the database access rule, no public route, a test that no response contains the full value, and the retention of the session.
- **A collision of 8-character prefixes is shown as a match.** Mitigated by the wording of the website and the fact that the value is labelled as a prefix in the contract.
- **An empty username is an empty string in a list that the website shows.** The website must render it as a placeholder; without that, the list shows blank entries.
- **Ordering of identity across lines.** A session whose lines carry different UUIDs keeps the last one. A bot that changes its UUID inside one TCP connection is shown with the last value only.

## Open questions

1. The stream carries the identity of the most recent session with a UUID (decision 5). Confirm, or prefer adding the fields to `GET /v1/bots` items as well.
2. Protocol versions are served as JSON strings (decision 6). The request asked for "the raw number". Confirm that the string form stays.
3. Should a later empty name in the same session replace an earlier non-empty name (current rule: yes, decision 1)? The alternative keeps the first non-empty name per session.
