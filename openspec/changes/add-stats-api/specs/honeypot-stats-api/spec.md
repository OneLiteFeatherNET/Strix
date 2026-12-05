## ADDED Requirements

### Requirement: One public endpoint serves three statistics ranges

THE service SHALL serve statistics on `GET /v1/stats` with a `range` parameter of `24h`, `7d` or `30d`. WHEN no range is given, THE service SHALL use `7d`. WHEN the range is anything else, THE service SHALL answer 400 with a JSON error body.

#### Scenario: No range given

- **WHEN** a client requests `/v1/stats` without a range
- **THEN** the response has range `7d`

#### Scenario: Unsupported range

- **WHEN** a client requests `/v1/stats?range=90d`
- **THEN** the response status is 400
- **AND** the body is a JSON object with an error message

### Requirement: The statistics response has one fixed shape

THE service SHALL answer `GET /v1/stats` with a JSON object that contains `generatedAt`, `range`, `totals`, `series` and the five top lists `topCountries`, `topClientBrands`, `topCommands`, `protocolVersions` and `payloadKinds`. Every top list SHALL be an array of objects with a `key` and an integer `count`.

#### Scenario: Complete response

- **WHEN** a client requests `/v1/stats?range=7d`
- **THEN** the response contains every field listed above
- **AND** `generatedAt` is the time at which the figures were computed, in UTC

### Requirement: Totals count what the honeypot recorded

THE service SHALL report in `totals`: `handshakes` as all handshakes, `statusPings` as handshakes with intent `status`, `loginAttempts` as login attempts, `commands` as commands, `chatMessages` as chat messages, `payloads` as payload detections of all kinds, and `uniqueSources` as the number of distinct source addresses with at least one handshake in the range.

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

### Requirement: Unique sources are counted for every range

THE service SHALL report `totals.uniqueSources` as an integer for `24h`, `7d` and `30d`, counted from the stored handshake events of the range. IF that count cannot be computed, THEN THE service SHALL report `totals.uniqueSources` as `null` and SHALL still serve every other field.

#### Scenario: Thirty days

- **WHEN** a client requests `range=30d`
- **THEN** `totals.uniqueSources` is an integer

#### Scenario: Database unavailable

- **GIVEN** the store that holds the handshake events cannot be queried
- **WHEN** a client requests `range=7d`
- **THEN** `totals.uniqueSources` is `null`
- **AND** every other total and the top lists are still served

### Requirement: Statistics contain no personal data

NO statistics response of `GET /v1/stats` SHALL contain a source address, a username, a chat or command text, a password, or any other value that identifies a single visitor. Keys in the top lists SHALL be country codes, normalized brand names, normalized command names, protocol version numbers or payload kinds only.

#### Scenario: Recorded address is not in the statistics

- **GIVEN** events in the store contain source addresses and usernames
- **WHEN** any statistics range is requested
- **THEN** neither the addresses nor the usernames appear anywhere in the response

### Requirement: The bot list shows each bot with its full address

THE service SHALL serve `GET /v1/bots` with one item per bot that has at least one session. Each item SHALL carry `ip` (the full source address), `asn`, `asOrg`, `country`, `firstSeen`, `lastSeen`, `sessions`, `maxStage`, `lastBrand` and `usernames` with at most five entries, most recent first. By default the list SHALL be sorted by `lastSeen`, newest first.

#### Scenario: Default list

- **GIVEN** three bots have sessions, last seen at different times
- **WHEN** a client requests `/v1/bots`
- **THEN** the items are ordered by `lastSeen`, newest first
- **AND** each item carries the bot's full address in `ip`

#### Scenario: Unknown sort value

- **WHEN** a client requests `/v1/bots?sort=name`
- **THEN** the response status is 400
- **AND** the body is a JSON object with an error message

### Requirement: The bot list filters by sort, stage, country and text

THE service SHALL accept `sort` with the values `last_seen`, `first_seen` and `sessions`; `stage` with the values `ping`, `login`, `chat_or_command` and `payload`; `country` as a two-letter ISO code in either case; and `q` of 1 to 64 characters. WHEN several filters are given, THE service SHALL return only the bots that match all of them. `q` SHALL match the start of the address or a case-insensitive part of the organisation name, and `LIKE` metacharacters in `q` SHALL match literally.

#### Scenario: Country filter

- **WHEN** a client requests `/v1/bots?country=de`
- **THEN** every item has `country` `DE`

#### Scenario: Stage filter

- **WHEN** a client requests `/v1/bots?stage=payload`
- **THEN** every item has `maxStage` `payload`

#### Scenario: Invalid country

- **WHEN** a client requests `/v1/bots?country=Germany`
- **THEN** the response status is 400

#### Scenario: Repeated parameter

- **WHEN** a client requests `/v1/bots?stage=login&stage=payload`
- **THEN** the response status is 400

### Requirement: The bot list is paginated with an opaque cursor

THE service SHALL return at most `limit` items per page, where `limit` is between 1 and 100 and defaults to 50. THE service SHALL return `nextCursor` as an opaque string when more items exist and as `null` on the last page. Following the cursor SHALL return the next items without repeats or gaps, also when new sessions arrive between two requests.

#### Scenario: Walking all pages

- **GIVEN** 120 bots with sessions
- **WHEN** a client follows `nextCursor` from the first page until it is `null`
- **THEN** every bot appears exactly once across the pages

#### Scenario: Malformed cursor

- **WHEN** a client requests `/v1/bots?cursor=not-a-cursor`
- **THEN** the response status is 400

#### Scenario: Limit out of range

- **WHEN** a client requests `/v1/bots?limit=500`
- **THEN** the response status is 400

### Requirement: Session items have one fixed shape

THE service SHALL return every session as a session item with exactly these keys: `sessionId`, `startedAt`, `endedAt`, `durationMs`, `protocolVersion`, `intent`, `serverAddress`, `username`, `brand`, `stage` and `events`. Each event SHALL have exactly the keys `t`, `event`, `command`, `text`, `payloadKind` and `payloadSource`. Absent values SHALL be `null`, not omitted. `endedAt` and `durationMs` SHALL be `null` while the session has no disconnect record.

#### Scenario: Session with disconnect

- **GIVEN** a session that started at 11:58:00 and was disconnected at 11:58:04 with a duration of 4120 ms
- **WHEN** the session is returned
- **THEN** `endedAt` is `11:58:04` and `durationMs` is `4120`

#### Scenario: Session without disconnect

- **GIVEN** a session with no disconnect record yet
- **WHEN** the session is returned
- **THEN** `endedAt` and `durationMs` are `null`

#### Scenario: Keys are exact

- **WHEN** a session item is serialised
- **THEN** its set of keys equals the set listed in this requirement, and no other key is present

### Requirement: Bot detail shows what a bot did and when

THE service SHALL serve `GET /v1/bots/{ip}` with the bot's fields as in the bot list and `recentSessions`. `recentSessions` SHALL hold at most 20 session items, newest first. Each session item's `events` SHALL hold at most 200 events, the first 200 in time order.

#### Scenario: Known bot

- **GIVEN** a bot at `203.0.113.7` with 25 sessions
- **WHEN** a client requests `/v1/bots/203.0.113.7`
- **THEN** `recentSessions` has 20 entries, the newest first
- **AND** each session's events are in time order

#### Scenario: Unknown address

- **WHEN** a client requests `/v1/bots/198.51.100.9`, which has no sessions
- **THEN** the response status is 404
- **AND** the response carries `Cache-Control: no-store`

#### Scenario: Address is not an IP

- **WHEN** a client requests `/v1/bots/not-an-ip`
- **THEN** the response status is 400

#### Scenario: Address with a zone suffix

- **WHEN** a client requests `/v1/bots/fe80::1%25eth0`
- **THEN** the response status is 400

#### Scenario: Non-canonical address

- **WHEN** a client requests `/v1/bots/2001:DB8::0001` for a stored address `2001:db8::1`
- **THEN** the response is the detail of `2001:db8::1`

### Requirement: The activity feed lists the newest sessions as activity items

THE service SHALL serve `GET /v1/activity` with the newest sessions across all bots, newest first. `limit` SHALL be between 1 and 100 and default to 50. Each item SHALL be a session item without `events`, plus `ip`, `country`, `asn` and `asOrg` of the bot. Each item SHALL have exactly these keys.

#### Scenario: Default feed

- **WHEN** a client requests `/v1/activity`
- **THEN** at most 50 items are returned, newest first
- **AND** each item has the keys of a session item except `events`, plus `ip`, `country`, `asn` and `asOrg`

#### Scenario: Limit above maximum

- **WHEN** a client requests `/v1/activity?limit=101`
- **THEN** the response status is 400

### Requirement: Suppressed addresses are excluded from the public views

THE service SHALL exclude every suppressed address (bot-profiles capability) from `GET /v1/bots`, `GET /v1/bots/{ip}`, `GET /v1/activity` and `totals.uniqueSources`. A request for a suppressed address SHALL return 404. THE service SHALL NOT filter the Mimir-derived `totals` and top lists per address, because the honeypot's metrics carry no address labels; those figures SHALL include suppressed traffic.

#### Scenario: Suppressed bot leaves the list

- **GIVEN** `203.0.113.7` was suppressed
- **WHEN** a client requests `/v1/bots` after the bot-view cache has expired
- **THEN** no item has `ip` `203.0.113.7`

#### Scenario: Suppressed bot detail

- **GIVEN** `203.0.113.7` was suppressed
- **WHEN** a client requests `/v1/bots/203.0.113.7`
- **THEN** the response status is 404

#### Scenario: Unique sources exclude suppressed addresses

- **GIVEN** `203.0.113.7` was the only address of a suppressed bot in the 7-day window
- **WHEN** a client requests `range=7d` after the statistics cache has expired
- **THEN** `totals.uniqueSources` does not count `203.0.113.7`

#### Scenario: Mimir totals are not filtered per address

- **GIVEN** `203.0.113.7` was suppressed after it sent handshakes
- **WHEN** a client requests `range=7d`
- **THEN** `totals.handshakes` is the Mimir value, which still includes those handshakes

### Requirement: Bot-supplied text is returned as plain strings

THE service SHALL return usernames, chat and command text, server addresses and brands sent by bots as JSON strings, unchanged from what was stored. THE service SHALL NOT interpret them as markup and SHALL NOT return them as HTML.

#### Scenario: Markup in chat text

- **GIVEN** a bot sent the chat text `<b>hi</b>`
- **WHEN** the bot's detail is requested
- **THEN** the event's `text` is the JSON string `<b>hi</b>`

### Requirement: Login passwords are never returned

THE service SHALL NOT return any password. For login, `l`, `register` and `reg` commands, the service SHALL return the command name in `command` and `null` in `text`.

#### Scenario: Login command

- **GIVEN** a bot sent `/login hunter2`
- **WHEN** the bot's detail is requested
- **THEN** the event has `command` `login` and `text` `null`
- **AND** the string `hunter2` appears nowhere in the response

### Requirement: Responses are cacheable by browsers and limited to the website origins

THE service SHALL send `Cache-Control: public, max-age=300` on successful statistics responses and `Cache-Control: public, max-age=60` on successful bot list, bot detail and activity responses. THE service SHALL allow cross-origin requests only from the origins on its configured allowlist, and SHALL NOT send an allow-origin header for any other origin.

#### Scenario: Request from the website

- **WHEN** the website origin on the allowlist requests the statistics
- **THEN** the response carries an allow-origin header for that origin

#### Scenario: Request from another origin

- **WHEN** an origin that is not on the allowlist requests the statistics
- **THEN** the response carries no allow-origin header

#### Scenario: Error responses are not cached

- **WHEN** a request fails with 400 or 404
- **THEN** the response carries `Cache-Control: no-store`
