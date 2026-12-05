## ADDED Requirements

### Requirement: The activity stream is served as Server-Sent Events

THE service SHALL serve `GET /v1/activity/stream` as a response with `Content-Type: text/event-stream`, `Cache-Control: no-store` and `X-Accel-Buffering: no`, and SHALL keep the response open until the stream ends. THE service SHALL answer any other method with `405` and a JSON error body.

#### Scenario: Stream opened

- **WHEN** a client requests `GET /v1/activity/stream`
- **THEN** the status is `200`
- **AND** the `Content-Type` header is `text/event-stream`
- **AND** the `Cache-Control` header is `no-store`
- **AND** the first line of the body is `retry: 3000`

#### Scenario: Wrong method

- **WHEN** a client sends `POST /v1/activity/stream`
- **THEN** the status is `405`
- **AND** the body is a JSON object with an error message

### Requirement: Each event carries one bot list item

THE service SHALL send each change as an event named `bot` whose `data` is one JSON object on one line, with exactly the fields and value rules of an item of `GET /v1/bots`. Its `id` SHALL be a sequence number that is strictly increasing within one replica.

#### Scenario: Event for a changed bot

- **GIVEN** a stream is open
- **WHEN** the ingester stores a new session for the bot at `203.0.113.7`
- **THEN** the stream sends an event `bot` whose `data` equals the `GET /v1/bots` item of that address at that time

#### Scenario: Ids increase

- **WHEN** two events are sent on the same replica
- **THEN** the second `id` is greater than the first

### Requirement: Changes are coalesced per bot

THE service SHALL send at most one `bot` event per bot address per second. A change that arrives within that second SHALL be sent at the end of the second with the newest state of the bot, so that no change is lost.

#### Scenario: Burst from one bot

- **GIVEN** the bot at `203.0.113.7` changes three times within one second
- **WHEN** the second ends
- **THEN** the stream has sent one `bot` event for that address in that second
- **AND** the event carries the state after the third change

#### Scenario: Two bots in one second

- **GIVEN** the bots at `203.0.113.7` and `198.51.100.9` both change in the same second
- **WHEN** the second ends
- **THEN** each address has one event

### Requirement: Suppressed addresses are never sent

THE service SHALL NOT send an event for a suppressed address, under any condition, including a change that happens while the stream is open.

#### Scenario: Suppressed bot changes

- **GIVEN** the address `203.0.113.7` is suppressed
- **WHEN** the ingester stores a session for that address
- **THEN** the stream sends no event for `203.0.113.7`

### Requirement: The stream sends no backlog and ignores Last-Event-ID

WHEN a stream opens, THE service SHALL send no event that happened before the connection. THE service SHALL ignore the `Last-Event-ID` request header.

#### Scenario: Reconnect with an old id

- **GIVEN** a client sends the header `Last-Event-ID: 12`
- **WHEN** the stream opens
- **THEN** the stream sends no past events
- **AND** the response is the same as for a request without that header

### Requirement: The stream sends a heartbeat every 25 seconds

WHILE a stream is open, THE service SHALL send the comment line `: ping` followed by a blank line every 25 seconds, so that an idle connection is not cut by the tunnel.

#### Scenario: Idle stream

- **GIVEN** no bot has changed for 25 seconds
- **WHEN** the 25 seconds have passed
- **THEN** the stream has sent one `: ping` comment

### Requirement: Streams are limited per replica and per client address

THE service SHALL keep at most `STRIX_STREAM_MAX` streams open per replica (default 500) and at most `STRIX_STREAM_MAX_PER_IP` streams open per client address (default 4). IF a limit would be exceeded, THEN THE service SHALL answer `429` with a `Retry-After` header of 30 seconds and a JSON error body, and SHALL NOT open the stream.

#### Scenario: Fifth stream from one address

- **GIVEN** one client address has four open streams
- **WHEN** it requests a fifth
- **THEN** the status is `429`
- **AND** the `Retry-After` header is `30`
- **AND** the body is a JSON object with an error message

#### Scenario: Slot released

- **GIVEN** one client address has four open streams
- **WHEN** one of them closes and the client requests another
- **THEN** the status is `200`

#### Scenario: Replica cap

- **GIVEN** the replica has `STRIX_STREAM_MAX` open streams
- **WHEN** a client requests a stream
- **THEN** the status is `429`

### Requirement: The client address is taken from the tunnel header only from a trusted peer

THE service SHALL use the first value of `CF-Connecting-IP` as the client address only when the TCP peer address is inside one of the networks in `STRIX_TRUSTED_PROXIES`. In every other case THE service SHALL use the TCP peer address. The default of `STRIX_TRUSTED_PROXIES` SHALL be the loopback and the private address ranges.

#### Scenario: Request through the tunnel

- **GIVEN** the TCP peer is `10.42.0.15` (inside the default ranges)
- **AND** the request carries `CF-Connecting-IP: 198.51.100.9`
- **WHEN** the client address is determined
- **THEN** the address is `198.51.100.9`

#### Scenario: Request from an untrusted peer

- **GIVEN** the TCP peer is `198.51.100.20`, outside `STRIX_TRUSTED_PROXIES`
- **AND** the request carries `CF-Connecting-IP: 203.0.113.7`
- **WHEN** the client address is determined
- **THEN** the address is `198.51.100.20`

### Requirement: Origins follow the CORS allowlist

WHEN a request carries an `Origin` header that is in `STRIX_ALLOWED_ORIGINS`, THE service SHALL answer with `Access-Control-Allow-Origin` set to that origin and `Vary: Origin`. WHEN a request carries an `Origin` header that is not in the allowlist, THE service SHALL answer `403` with a JSON error body and open no stream. WHEN a request carries no `Origin` header, THE service SHALL serve the stream without CORS headers.

#### Scenario: Allowed origin

- **GIVEN** `https://www.onelitefeather.net` is in the allowlist
- **WHEN** a browser requests the stream with that origin
- **THEN** the status is `200`
- **AND** `Access-Control-Allow-Origin` is `https://www.onelitefeather.net`

#### Scenario: Disallowed origin

- **WHEN** a request carries `Origin: https://example.org`
- **THEN** the status is `403`
- **AND** the body is a JSON object with an error message

#### Scenario: Non-browser client

- **WHEN** a request carries no `Origin` header
- **THEN** the status is `200`

### Requirement: Slow subscribers are disconnected

THE service SHALL buffer at most 64 undelivered events per stream. IF a stream's buffer is full when a new event is sent to it, THEN THE service SHALL close that stream, and the client's browser SHALL reconnect after `retry`. A slow stream SHALL NOT delay the events of other streams.

#### Scenario: Client stops reading

- **GIVEN** a client holds a stream open but reads nothing
- **WHEN** 65 events are sent to that stream
- **THEN** the server closes that stream
- **AND** the other open streams receive every event

### Requirement: Streams end gracefully on shutdown

WHEN the service receives `SIGTERM`, THE service SHALL stop accepting new streams (answering `503` with `Retry-After: 5` and a JSON error body), end every open stream, and finish within 10 seconds.

#### Scenario: Shutdown with open streams

- **GIVEN** three streams are open
- **WHEN** the service receives `SIGTERM`
- **THEN** each stream ends
- **AND** the process exits within 10 seconds
- **AND** a request that arrives after the signal gets `503`

### Requirement: The stream publishes no more than the bot list

THE service SHALL include in a stream event only the fields that `GET /v1/bots` already publishes for that bot. No password, no raw event, and no field that the list does not carry SHALL appear in the stream.

#### Scenario: Event payload

- **WHEN** any `bot` event is sent
- **THEN** its `data` has the same keys as an item of `GET /v1/bots`
