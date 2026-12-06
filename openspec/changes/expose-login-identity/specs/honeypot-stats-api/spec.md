## MODIFIED Requirements

### Requirement: Session items have one fixed shape

THE service SHALL return every session as a session item with exactly these keys: `sessionId`, `startedAt`, `endedAt`, `durationMs`, `protocolVersion`, `intent`, `serverAddress`, `username`, `brand`, `stage`, `clientUuid`, `clientUuidKind` and `events`. Each event SHALL have exactly the keys `t`, `event`, `command`, `text`, `payloadKind` and `payloadSource`. Absent values SHALL be `null`, not omitted. `endedAt` and `durationMs` SHALL be `null` while the session has no disconnect record. `username` SHALL be the empty string when the session's login name was empty, and `null` when no login attempt of the session carried a name. `clientUuid` SHALL be the first eight lowercase hexadecimal characters of the client UUID, or `null`. `clientUuidKind` SHALL be `offline` or `other`, and SHALL be `null` whenever `clientUuid` is `null`.

#### Scenario: Session with disconnect

- **GIVEN** a session that started at 11:58:00 and was disconnected at 11:58:04 with a duration of 4120 ms
- **WHEN** the session is returned
- **THEN** `endedAt` is `11:58:04` and `durationMs` is `4120`

#### Scenario: Session without disconnect

- **GIVEN** a session with no disconnect record yet
- **WHEN** the session is returned
- **THEN** `endedAt` and `durationMs` are `null`

#### Scenario: Empty login name

- **GIVEN** a session whose login name was sent as the empty string
- **WHEN** the session is returned
- **THEN** `username` is `""`

#### Scenario: Client identity

- **GIVEN** a session stored with the client UUID `1a2b3c4d-1111-4222-8333-444455556666` and kind `offline`
- **WHEN** the session is returned
- **THEN** `clientUuid` is `1a2b3c4d` and `clientUuidKind` is `offline`

#### Scenario: Keys are exact

- **WHEN** a session item is serialised
- **THEN** its set of keys equals the set listed in this requirement, and no other key is present

## ADDED Requirements

### Requirement: The full client UUID is never published

THE service SHALL NOT return a full client UUID in any response, error body, statistics document or log line. THE service SHALL publish a client UUID only as the eight-character `clientUuid` of a session item or of the activity stream. The eight characters SHALL be the first group of the UUID, in lower case.

#### Scenario: Full UUID in the store

- **GIVEN** a session stored with the client UUID `1a2b3c4d-1111-4222-8333-444455556666`
- **WHEN** the bot detail, the activity feed and the activity stream are requested
- **THEN** no response body contains the string `1a2b3c4d-1111-4222-8333-444455556666`
- **AND** no response body contains `1111-4222-8333-444455556666`

#### Scenario: Shortened value

- **GIVEN** the same session
- **WHEN** the bot detail is requested
- **THEN** `clientUuid` is the eight-character string `1a2b3c4d`
