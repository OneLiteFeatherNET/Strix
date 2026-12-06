## ADDED Requirements

### Requirement: Bot items and bot detail report rate-limit state

THE service SHALL include in every bot item of `GET /v1/bots` and in the body of `GET /v1/bots/{ip}` the fields `rateLimited`, `rateLimitedSince`, `rateLimitedUntil` and `rateLimitOffenses`.

#### Scenario: Field meanings

- **GIVEN** any bot
- **WHEN** its item is read
- **THEN** `rateLimited` is a boolean that is `true` only for an open offense whose ban has not expired, `rateLimitedSince` and `rateLimitedUntil` are the `detected_at` and `ban_until` of that offense in the timestamp format of `firstSeen` or `null`, and `rateLimitOffenses` is an integer counting the offenses detected within the lookback window, `0` when there are none

#### Scenario: Rate-limited bot

- **GIVEN** `203.0.113.7` has an open offense detected at `2026-12-06T10:00:00Z` with `ban_until` `2026-12-06T16:00:00Z`, and it is its second offense in the window
- **WHEN** a client requests `/v1/bots/203.0.113.7`
- **THEN** the body has `rateLimited` `true`, `rateLimitedSince` `"2026-12-06T10:00:00Z"`, `rateLimitedUntil` `"2026-12-06T16:00:00Z"` and `rateLimitOffenses` `2`

#### Scenario: Bot never rate-limited

- **GIVEN** `203.0.113.7` has no open offense
- **WHEN** a client requests `/v1/bots`
- **THEN** its item has `rateLimited` `false`, `rateLimitedSince` `null` and `rateLimitedUntil` `null`

### Requirement: Bot items and sessions report traffic

THE service SHALL include in every bot item of `GET /v1/bots` and in the body of `GET /v1/bots/{ip}` the integers `bytesIn` and `bytesOut`, the bytes of the bot's retained sessions, and SHALL include in each session of `GET /v1/bots/{ip}` the integers `bytesIn` and `bytesOut`. A value that is not known SHALL be `null`.

#### Scenario: Session with bytes

- **GIVEN** a session with 1200 bytes in and 5400 bytes out
- **WHEN** a client requests its bot's detail
- **THEN** the session has `bytesIn` 1200 and `bytesOut` 5400

#### Scenario: Bot without measured traffic

- **GIVEN** a bot none of whose sessions has bytes
- **WHEN** it is listed
- **THEN** `bytesIn` and `bytesOut` are `null`

### Requirement: The bot list filters on rate-limit state

THE service SHALL accept the query parameter `rate_limited`, whose only valid value is `true`. With `rate_limited=true`, `GET /v1/bots` SHALL return only bots with `rateLimited` `true`, combined with the other filters as an AND.

#### Scenario: Only rate-limited bots

- **GIVEN** two bots, one with an open offense whose ban is active
- **WHEN** a client requests `/v1/bots?rate_limited=true`
- **THEN** the response contains only the bot with the active ban

#### Scenario: Invalid value

- **GIVEN** any store state
- **WHEN** a client requests `/v1/bots?rate_limited=yes`
- **THEN** the response is 400 with the error body and the store is not queried

#### Scenario: Repeated parameter

- **GIVEN** any store state
- **WHEN** a client requests `/v1/bots?rate_limited=true&rate_limited=true`
- **THEN** the response is 400 with the error body

### Requirement: The statistics document reports traffic totals and rate-limited sources

THE service SHALL include in `GET /v1/stats` for the requested range the integers `totals.bytesIn` and `totals.bytesOut`, computed as stated in the `bot-traffic` capability, or `null`, and SHALL include `rateLimitedSources`, the number of open offenses whose ban has not expired, excluding suppressed addresses, independent of the range. The value is read from PostgreSQL only.

#### Scenario: Range totals

- **GIVEN** traffic of 200 bytes in from sessions that started within the range
- **WHEN** a client requests `/v1/stats?range=7d`
- **THEN** `totals.bytesIn` is 200

#### Scenario: Rate-limited sources

- **GIVEN** three open offenses with bans in the future, one of them for a suppressed address
- **WHEN** a client requests `/v1/stats`
- **THEN** `rateLimitedSources` is 2

#### Scenario: Feature disabled

- **GIVEN** the rate-limit feature is not configured
- **WHEN** a client requests `/v1/stats`
- **THEN** `rateLimitedSources` is `0` and the response is 200

### Requirement: The statistics document reports the peak bit rate

THE service SHALL include in `GET /v1/stats` the integer `peakBitsPerSecond` and the string `trafficBasis` with the value `payload-estimate`. `peakBitsPerSecond` SHALL be the maximum over the requested range of the sum of the Lanius byte rate times 8, rounded to the nearest integer, computed from Mimir with the instant query `max_over_time(sum(rate(lanius_bytes_total[5m]))[<range>:5m]) * 8`, where `<range>` is `24h`, `7d` or `30d`.

#### Scenario: Peak over the week

- **GIVEN** Mimir returns a maximum of 512000000 over the range
- **WHEN** a client requests `/v1/stats?range=7d`
- **THEN** `peakBitsPerSecond` is 512000000

#### Scenario: No traffic samples

- **GIVEN** Mimir returns no sample for `lanius_bytes_total`
- **WHEN** a client requests `/v1/stats`
- **THEN** `peakBitsPerSecond` is `null`, not `0`, and the rest of the document is unchanged

#### Scenario: Basis is declared

- **GIVEN** any state of the store and of Mimir
- **WHEN** a client requests `/v1/stats`
- **THEN** the response contains `"trafficBasis": "payload-estimate"`

### Requirement: The statistics document reports the link capacity

THE service SHALL include in `GET /v1/stats` the integer `linkCapacityBitsPerSecond`, the value of `STRIX_LINK_CAPACITY_BPS`, which defaults to `1000000000`.

#### Scenario: Default capacity

- **GIVEN** `STRIX_LINK_CAPACITY_BPS` is not set
- **WHEN** a client requests `/v1/stats`
- **THEN** `linkCapacityBitsPerSecond` is 1000000000

### Requirement: Units and nulls of the new fields

Byte fields SHALL be JSON integers in bytes with no rounding, bit rates SHALL be JSON integers in bits per second, and `rateLimitedSources` SHALL be a non-negative integer. A field that cannot be determined SHALL be `null`; it SHALL NOT be `0`, and it SHALL NOT be omitted.

#### Scenario: Null is not zero

- **GIVEN** a bot whose sessions have no measured bytes
- **WHEN** it is listed
- **THEN** `bytesIn` is `null`
