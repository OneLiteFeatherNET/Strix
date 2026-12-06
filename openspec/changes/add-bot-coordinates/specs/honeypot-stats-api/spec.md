## ADDED Requirements

### Requirement: The map endpoint aggregates bots by rounded coordinate

THE service SHALL serve `GET /v1/map` with the optional parameter `range`, which SHALL be `24h`, `7d` or `30d` and SHALL default to `24h`. For a request, THE service SHALL compute `cutoff` as the generation time minus the range. A bot SHALL be included when it has coordinates, is not suppressed and has at least one session with `started_at` at or after `cutoff`. THE service SHALL group the included bots by their `(lat, lon)` pair.

#### Scenario: Bots at one coordinate form one point

- **GIVEN** three bots at `lat` `60.2` and `lon` `24.9`, each with a session in the last 24 hours, with 2, 3 and 5 sessions in the range
- **WHEN** a client requests `GET /v1/map?range=24h`
- **THEN** the points contain one point with `lat` `60.2`, `lon` `24.9`, `bots` `3` and `sessions` `10`

#### Scenario: Old sessions are outside the range

- **GIVEN** bot `203.0.113.7` at `lat` `52.5` whose last session started 8 days ago
- **WHEN** a client requests `GET /v1/map?range=7d`
- **THEN** no point has `lat` `52.5` for that bot

#### Scenario: Suppressed bots are not counted

- **GIVEN** bot `203.0.113.7` at `lat` `52.5` is suppressed
- **WHEN** a client requests `GET /v1/map?range=30d`
- **THEN** the point at `lat` `52.5` is absent unless another bot is at that coordinate

#### Scenario: Bots without coordinates are not counted

- **GIVEN** a bot with null coordinates and a session in the last hour
- **WHEN** a client requests `GET /v1/map`
- **THEN** that bot appears in no point

### Requirement: The map response carries no address and no bot text

THE service SHALL answer `GET /v1/map` with a JSON object with exactly the keys `generatedAt`, `range` and `points`, and each point with exactly the keys `lat`, `lon`, `bots`, `sessions` and `lastSeen`. `lastSeen` SHALL be the latest counted `started_at` of the point, in RFC 3339 UTC to the second. NO response of `GET /v1/map` SHALL contain an address or bot text.

#### Scenario: Exact keys

- **WHEN** a client requests `GET /v1/map?range=7d`
- **THEN** the response has the keys `generatedAt`, `range` and `points` and nothing else at the top level
- **AND** `range` is `7d`

#### Scenario: No address in the response

- **GIVEN** the store holds bots with addresses at coordinates
- **WHEN** a client requests `GET /v1/map`
- **THEN** no IP address appears anywhere in the response body

### Requirement: Points are sorted and capped

THE service SHALL sort the points by `bots` descending, then by `lat` ascending, then by `lon` ascending, and SHALL return at most 500 points.

#### Scenario: Sort order with ties

- **GIVEN** points at `(48.1, 11.6)` and `(52.5, 13.4)` both with `bots` 4
- **WHEN** a client requests `GET /v1/map`
- **THEN** `48.1` appears before `52.5`

#### Scenario: Cap

- **GIVEN** 600 distinct coordinates in the range
- **WHEN** a client requests `GET /v1/map`
- **THEN** the response has 500 points, the 500 with the largest `bots`

### Requirement: Invalid map parameters are rejected

THE service SHALL answer 400 with the JSON error body `{"error": "<message>"}` for a `range` that is empty, not one of `24h`, `7d` or `30d`, or repeated. The 400 response SHALL carry `Cache-Control: no-store` and the store SHALL NOT be called.

#### Scenario: Unknown range

- **WHEN** a client requests `GET /v1/map?range=1h`
- **THEN** the response status is 400
- **AND** the body is a JSON object with an `error` message

#### Scenario: Repeated range

- **WHEN** a client requests `GET /v1/map?range=24h&range=7d`
- **THEN** the response status is 400

#### Scenario: Default range

- **WHEN** a client requests `GET /v1/map` without `range`
- **THEN** the response status is 200 and `range` is `24h`

### Requirement: Bot views carry the coordinate fields without other changes

THE service SHALL add `lat` and `lon` to the bot list, the bot detail and the activity responses as specified in the `bot-coordinates` capability. THE service SHALL NOT remove, rename or change the type of any existing field of these responses.

#### Scenario: Additive change

- **GIVEN** a bot list response from before this change
- **WHEN** the same request is answered after this change
- **THEN** every key of the earlier response is present with the same type
- **AND** the only new keys are `lat` and `lon`
