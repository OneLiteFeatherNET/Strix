## MODIFIED Requirements

### Requirement: Each event carries one bot list item

THE service SHALL send each change as an event named `bot` whose `data` is one JSON object on one line. The object SHALL have the same fields and value rules as an item of `GET /v1/bots`, plus `clientUuid` and `clientUuidKind`. Those two fields SHALL be the identity of the bot's most recent session that carries a client UUID, ordered by start time and then by session identifier, and SHALL be `null` when no session of the bot carries one. Its `id` SHALL be a sequence number that is strictly increasing within one replica.

#### Scenario: Event for a changed bot

- **GIVEN** a stream is open
- **WHEN** the ingester stores a new session for the bot at `203.0.113.7`
- **THEN** the stream sends an event `bot` whose `data` has the fields of the `GET /v1/bots` item of that address at that time
- **AND** its `clientUuid` and `clientUuidKind` are those of the bot's most recent session with a client UUID

#### Scenario: Ids increase

- **WHEN** two events are sent on the same replica
- **THEN** the second `id` is greater than the first

### Requirement: The stream publishes no more than the bot list

THE service SHALL include in a stream event only the fields that `GET /v1/bots` already publishes for that bot, and the two client identity fields `clientUuid` and `clientUuidKind`. No password, no raw event, and no full client UUID SHALL appear in the stream.

#### Scenario: Event payload

- **WHEN** any `bot` event is sent
- **THEN** its `data` has the keys of an item of `GET /v1/bots` and the keys `clientUuid` and `clientUuidKind`, and no other key

#### Scenario: Full UUID in a stream event

- **GIVEN** the most recent session with a UUID of the bot has the client UUID `1a2b3c4d-1111-4222-8333-444455556666`
- **WHEN** the `bot` event is sent
- **THEN** `clientUuid` is `1a2b3c4d` and the full UUID appears nowhere in the event
