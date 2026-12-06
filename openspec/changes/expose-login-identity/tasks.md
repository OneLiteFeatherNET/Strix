# Tasks: expose-login-identity

**Ships as:** `feat(api)`. Proposal pull request `docs(openspec): propose expose-login-identity`; code pull request `feat(api): expose usernames and shortened client uuids of login attempts`.

**Test runs:** unit tests run with `go test ./...` and need no database, no network and no sleep. The store and migration tests carry the build tag `integration`, start PostgreSQL through Testcontainers, and run locally through the slot runner: `heavy go test -tags integration -p 1 ./...`. Each test builds its own fixture; no test reads the process environment or the system clock.

**Dependencies**

- Inbound from Lanius (separate change, not yet written): the attributes `lanius.client_uuid` and `lanius.client_uuid_kind` on `login` lines. Strix can be deployed before Lanius; until then no line carries them and the public values stay `null`.
- Inbound from `add-stats-api` and `add-activity-stream`: the session item, the activity item, the bot loader and the stream payload. This change extends them.
- Outbound to the website: it renders `username` `""` as a placeholder and accepts `clientUuid` and `clientUuidKind` as `null`.
- The proposal pull request is merged before the code pull request is opened. The code pull request contains no file under `openspec/`. Checkboxes are ticked in a follow-up pull request.

## 0. Proposal

- [ ] 0.1 (manual) Open and merge the proposal pull request `docs(openspec): propose expose-login-identity` from branch `docs/propose-login-identity`. It contains only `openspec/changes/expose-login-identity/`. Verification: `openspec validate expose-login-identity --strict` passes on `main`.

## 1. Parsing of the login identity (red, green)

- [ ] 1.1 Red: a `login` line with `lanius.username` `""` yields a parsed session username that is the empty string, not nil.
- [ ] 1.2 Red: a `handshake` line without `lanius.username` yields a nil session username.
- [ ] 1.3 Red: a `lanius.username` that is a JSON number yields a nil session username.
- [ ] 1.4 Red: a valid `lanius.client_uuid` in upper case is stored in lower case, together with its kind `offline` or `other`.
- [ ] 1.5 Red: a `lanius.client_uuid` that is not canonical (33 characters, no hyphens, a non-hex character, or a JSON number) yields nil for the UUID and for the kind, and the event is still returned as parsed.
- [ ] 1.6 Red: `lanius.client_uuid_kind` with any value other than `offline` or `other` yields nil for the kind and keeps the UUID.
- [ ] 1.7 Red: `lanius.client_uuid_kind` without a valid UUID on the same line yields nil for the kind.
- [ ] 1.8 Red: a dropped identity value increments the `invalid_client_uuid` or `invalid_client_uuid_kind` count and its content does not appear in the cycle log (captured log handler).
- [ ] 1.9 Green: the constants `AttrClientUUID` and `AttrClientUUIDKind` in `contract.go`, a `usernameValue` that keeps `""`, and the UUID and kind parser in `parse.go`.

## 2. Session merge in the ingester (red, green)

- [ ] 2.1 Red: two lines of one session, the first with username `steve`, the second with `""`, leave the session username `""`.
- [ ] 2.2 Red: a line of a session without `lanius.username` leaves the stored username unchanged.
- [ ] 2.3 Red: a line with a valid UUID and kind sets both on the session; a later line of the same session without a UUID leaves both unchanged.
- [ ] 2.4 Red: a later line with a UUID replaces both the UUID and the kind of the earlier line, never only one of them.
- [ ] 2.5 Green: the session facts and `mergeSessions` in `internal/ingest` and `internal/store/postgres/store.go` for the two new fields and the empty username.

## 3. Migration 0003 (red, integration, green)

- [ ] 3.1 Red (integration): the migration runner applies `0003_client_identity.sql` on top of `0001` and `0002`; a session row inserted before the migration keeps every value and reads NULL for `client_uuid` and `client_uuid_kind`.
- [ ] 3.2 Red (integration): inserting a session with `client_uuid_kind` `mojang` is rejected by the check constraint.
- [ ] 3.3 Red (integration): inserting a session with a kind and no UUID is rejected by `sessions_kind_needs_uuid`.
- [ ] 3.4 Red (integration): `client_uuid` has the type `uuid`; a text value that is not a UUID is rejected.
- [ ] 3.5 Green: `internal/store/migrate/migrations/0003_client_identity.sql` as in `design.md`, decision 7.

## 4. Write and read path in PostgreSQL (red, green)

- [ ] 4.1 Red (integration): a batch whose session has username `""` stores `""`; a second session of the same bot with no username leaves the first one's `""`; `bots.usernames` of the bot contains `""` once.
- [ ] 4.2 Red (integration): a batch with a UUID and kind stores both; a later batch without the attributes keeps both (COALESCE), and the session counts as unchanged for the notification.
- [ ] 4.3 Red (integration): a batch that only adds the UUID to an existing session changes the session and produces one notification for its address.
- [ ] 4.4 Red (integration): `BotDetail` and `Activity` return the prefix as `ClientUUIDPrefix` of eight lowercase characters, and the store row type has no field for the full value (compile-time check in the test file).
- [ ] 4.5 Red (integration): `BotsByAddress` returns the identity of the most recent session that has a UUID, ignoring newer sessions without one; `null` when none has.
- [ ] 4.6 Green: the upsert with 13 unnest parameters and the kind rule of `design.md`, decision 8; `sessionColumns` with the prefix expression; the two lateral joins for the bot loader.

## 5. Public API (red, green)

All API tests use the in-memory store (`internal/store/storetest`) and the golden files of `internal/api/testdata`.

- [ ] 5.1 Red: a session item with the stored UUID `1a2b3c4d-1111-4222-8333-444455556666` and kind `offline` has `clientUuid` `1a2b3c4d` and `clientUuidKind` `offline`.
- [ ] 5.2 Red: a session item without UUID has `clientUuid` and `clientUuidKind` `null`, and the keys are present.
- [ ] 5.3 Red: the key set of a session item equals the twelve keys plus `events` of the honeypot-stats-api spec (schema test); the activity item key set is the session item key set without `events`, plus `ip`, `country`, `asn` and `asOrg`.
- [ ] 5.4 Red: `username` of `""` is serialised as `""`; `username` of nil as `null`.
- [ ] 5.5 Red: no body of `GET /v1/bots`, `GET /v1/bots/{ip}`, `GET /v1/activity` and no error body contains the full UUID fixture, nor the part after its first group (`-1111-4222-8333-444455556666`).
- [ ] 5.6 Red: the bot list shows `""` in `usernames` at its recency position, at most once, and the list still shows five entries at most.
- [ ] 5.7 Red: the `bot` stream event for the fixture carries `clientUuid` and `clientUuidKind` of the most recent session with a UUID, and no full UUID (golden test shared with the bot list mapper).
- [ ] 5.8 Green: the session item mapping, the activity mapping and the bot loader in `internal/api/view.go` and `internal/api/stream.go`.

## 6. Characterisation of protocol versions (red, green)

These tests lock the current behaviour that `design.md`, decision 6 records. They change no production code unless a test shows the current behaviour differs from the record.

- [ ] 6.1 Red: a handshake with `lanius.protocol_version` 99999 is stored as the text `99999` and returned as the JSON string `"99999"`.
- [ ] 6.2 Red: `lanius.protocol_version` -1 and 1000000 are stored and returned the same way (text, JSON string); neither is dropped.
- [ ] 6.3 Red: `GET /v1/groups?by=protocol` puts 99999 in its own group with a numeric `protocolVersion`, and a version of ten digits in the `unknown` group.
- [ ] 6.4 Green: none expected. If a test fails, record the difference in `design.md` decision 6 before changing code.

## 7. Implementation check

- [ ] 7.1 `go test ./...`, `go test -tags integration -p 1 ./...` (through `heavy`), `gofmt -l .` (prints nothing) and `go vet ./...` pass.
- [ ] 7.2 The full UUID fixture appears in no test golden file of an HTTP response (`grep -r 1a2b3c4d-1111 internal/api/testdata` finds nothing).
- [ ] 7.3 No file under `openspec/` is changed by the code pull request.

## 8. Live verification (manual, after the Lanius change and the Strix release)

- [ ] 8.1 (manual) Confirm on the live Loki that a `login` line carries `lanius.client_uuid` and `lanius.client_uuid_kind` in its `attributes` object, and that `lanius.username` is present. Verification: the three keys and their value types are recorded in the code pull request; if they differ from `contract.go`, the constants and golden tests are updated before the code pull request is opened.
- [ ] 8.2 (manual) After deployment, `GET /v1/bots/{ip}` for a bot that logged in with an empty name shows `username` `""`, and a `clientUuid` of eight lowercase hex characters for a session that sent a UUID. Verification: the response is recorded in the code pull request with the address masked.
- [ ] 8.3 (manual) Confirm that no response of the public API contains a full UUID (`curl` the three endpoints and grep for the 36-character pattern). Verification: zero matches.

## 9. Code pull request

- [ ] 9.1 Open the code pull request `feat(api): expose usernames and shortened client uuids of login attempts` from the implementation branch against `main`. Verification: the pull request title passes the Conventional Commits check and the `go` and `pr-lint` checks pass.
