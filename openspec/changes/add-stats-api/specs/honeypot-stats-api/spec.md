## ADDED Requirements

### Requirement: One public endpoint serves three ranges

THE service SHALL serve statistics on `GET /v1/stats` with a `range` parameter of `24h`, `7d` or `30d`. WHEN no range is given, THE service SHALL use `7d`. WHEN the range is anything else, THE service SHALL answer 400 with a JSON error body.

#### Scenario: No range given

- **WHEN** a client requests `/v1/stats` without a range
- **THEN** the response has range `7d`

#### Scenario: Unsupported range

- **WHEN** a client requests `/v1/stats?range=90d`
- **THEN** the response status is 400
- **AND** the body is a JSON object with an error message

### Requirement: The response has one fixed shape

THE service SHALL answer with a JSON object that contains `generatedAt`, `range`, `totals`, `series` and the five top lists `topCountries`, `topClientBrands`, `topCommands`, `protocolVersions` and `payloadKinds`. Every top list SHALL be an array of objects with a `key` and an integer `count`.

#### Scenario: Complete response

- **WHEN** a client requests `/v1/stats?range=7d`
- **THEN** the response contains every field listed above
- **AND** `generatedAt` is the time at which the figures were computed, in UTC

### Requirement: Totals count what the honeypot recorded

THE service SHALL report in `totals`: `handshakes` as all handshakes, `statusPings` as handshakes with intent `status`, `loginAttempts` as login attempts, `commands` as commands, `chatMessages` as chat messages, `payloads` as payload detections of all kinds, and `uniqueSources` as the number of distinct source addresses of handshakes.

#### Scenario: Status pings are a subset of handshakes

- **GIVEN** the honeypot recorded 100 handshakes, 70 of them with intent `status`
- **WHEN** the 7-day statistics are requested
- **THEN** `totals.handshakes` is 100 and `totals.statusPings` is 70

### Requirement: The time series resolution follows the range

THE service SHALL return a `series` whose `step` is `1h` for `24h`, `6h` for `7d` and `1d` for `30d`. Each point SHALL carry a timestamp `t`, `statusPings` and `logins` for that step.

#### Scenario: Seven-day series

- **WHEN** a client requests `range=7d`
- **THEN** `series.step` is `6h`
- **AND** each point's `t` is a multiple of six hours in UTC

### Requirement: Top lists are short, sorted and integer

THE service SHALL return at most ten entries per top list, sorted by `count` in descending order, with integer counts.

#### Scenario: More than ten countries

- **GIVEN** twelve countries recorded handshakes in the range
- **WHEN** the statistics are requested
- **THEN** `topCountries` has ten entries
- **AND** the entries are in descending order of `count`

#### Scenario: Command list shows the catch-all

- **GIVEN** commands outside the allowlist were recorded
- **WHEN** the statistics are requested
- **THEN** every key in `topCommands` is either an allowlisted command name or `other`

### Requirement: Unique sources are not published for thirty days

THE service SHALL report `uniqueSources` as a number for `24h` and `7d`. FOR `30d` THE service SHALL report `uniqueSources` as `null`, because the event store keeps seven days of source addresses.

#### Scenario: Seven days

- **WHEN** a client requests `range=7d`
- **THEN** `totals.uniqueSources` is an integer

#### Scenario: Thirty days

- **WHEN** a client requests `range=30d`
- **THEN** `totals.uniqueSources` is `null`
- **AND** every other total is still an integer

### Requirement: No response contains personal data

NO response of the service SHALL contain a source address, a username, a chat or command text, a password, or any other value that identifies a single visitor. Keys in the top lists SHALL be country codes, normalized brand names, normalized command names, protocol version numbers or payload kinds only.

#### Scenario: Recorded address is not published

- **GIVEN** events in the store contain source addresses and usernames
- **WHEN** any range is requested
- **THEN** neither the addresses nor the usernames appear anywhere in the response

### Requirement: Responses are cacheable by browsers and limited to the website origins

THE service SHALL send `Cache-Control: public, max-age=300` on successful responses. THE service SHALL allow cross-origin requests only from the origins on its configured allowlist, and SHALL NOT send an allow-origin header for any other origin.

#### Scenario: Request from the website

- **WHEN** the website origin on the allowlist requests the statistics
- **THEN** the response carries an allow-origin header for that origin

#### Scenario: Request from another origin

- **WHEN** an origin that is not on the allowlist requests the statistics
- **THEN** the response carries no allow-origin header
