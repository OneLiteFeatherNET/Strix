## ADDED Requirements

### Requirement: A session stores the bytes its disconnect record reports

THE service SHALL store `lanius.bytes_in` and `lanius.bytes_out` from the `disconnect` record of a session as the session's `bytes_in` and `bytes_out`. A value that is absent, not a number, negative or above 2^63-1 SHALL be stored as unknown, and the event SHALL still be stored.

#### Scenario: Disconnect with bytes

- **GIVEN** a disconnect record with `lanius.bytes_in` 1200 and `lanius.bytes_out` 5400
- **WHEN** the session is stored
- **THEN** the session has `bytesIn` 1200 and `bytesOut` 5400

#### Scenario: Session without a disconnect

- **GIVEN** a session that has handshake and chat events but no disconnect record
- **WHEN** it is read
- **THEN** its `bytesIn` and `bytesOut` are `null`

#### Scenario: Negative value

- **GIVEN** a disconnect record with `lanius.bytes_out` -5
- **WHEN** the session is stored
- **THEN** `bytesOut` is `null` and the event is stored

### Requirement: A bot's traffic is the sum of its measured sessions, added once

THE service SHALL add a session's bytes to its bot's `bytes_in` and `bytes_out` once, when the session's value changes from unknown to a number. A bot's totals SHALL be `null` while none of its sessions has a value, and the sum over its measured sessions otherwise.

#### Scenario: Replayed batch

- **GIVEN** a session whose disconnect has been stored with 1200 bytes in
- **WHEN** the same batch is ingested again
- **THEN** the bot's `bytesIn` is still 1200

#### Scenario: Bot without measured sessions

- **GIVEN** a bot whose sessions all predate the traffic measurement
- **WHEN** it is listed
- **THEN** `bytesIn` and `bytesOut` are `null`, not 0

### Requirement: Retention and suppression keep the totals consistent

THE service SHALL subtract the bytes of every session that retention or suppression deletes from its bot in the same transaction, so that a bot's totals equal the sums over its retained sessions.

#### Scenario: Session expires

- **GIVEN** a bot with two sessions of 1000 and 500 bytes in, and the first is older than 365 days
- **WHEN** retention runs
- **THEN** the bot's `bytesIn` is 500

### Requirement: Range totals count sessions that started in the range

THE service SHALL report `totals.bytesIn` and `totals.bytesOut` of `GET /v1/stats` as the sums over the retained sessions that started within the requested range, that belong to no suppressed address and that have a value. They SHALL be `null` when no such session has a value.

#### Scenario: Range excludes older sessions

- **GIVEN** a session of 800 bytes that started 8 days ago and one of 200 bytes that started yesterday
- **WHEN** `range=7d` is requested
- **THEN** `totals.bytesIn` is 200

### Requirement: Traffic figures are estimates of payload

THE service SHALL describe every traffic figure as payload bytes that Lanius sent and received. The figures SHALL NOT include TCP/IP headers, retransmissions, or traffic that the firewall dropped before it reached Lanius. `GET /v1/stats` SHALL carry `trafficBasis` with the value `payload-estimate`, and the public documentation of the endpoints SHALL state the same limits.

#### Scenario: Basis is declared

- **GIVEN** any state of the store
- **WHEN** `GET /v1/stats` is requested
- **THEN** the response contains `"trafficBasis": "payload-estimate"`

### Requirement: Byte counts from before the measurement are not invented

THE service SHALL NOT estimate bytes for sessions or bots that have no measured value, and SHALL NOT back-fill from Mimir.

#### Scenario: Measurement starts later

- **GIVEN** Lanius began sending bytes on a given day
- **WHEN** a bot's earlier sessions are read
- **THEN** their bytes are `null`
