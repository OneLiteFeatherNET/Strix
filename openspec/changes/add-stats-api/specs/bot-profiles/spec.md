## ADDED Requirements

### Requirement: A bot is identified by its source address and each connection is a session

THE service SHALL identify a bot by its source address. THE service SHALL record each TCP connection as one session, identified by the session identifier that Lanius sends with every event, and SHALL attach each event to its session.

#### Scenario: Two connections from one address

- **GIVEN** one address opened two connections with different session identifiers
- **WHEN** the data is stored
- **THEN** the address has one bot profile with two sessions

### Requirement: A bot's stage is the furthest step it reached

THE service SHALL assign each session one stage, the furthest step it reached: `ping` for a status handshake, `login` for a login handshake or a login-type command, `chat_or_command` for chat or a command, and `payload` for a payload detection. A session's stage SHALL NOT decrease. A bot's stage is the highest stage among its sessions.

#### Scenario: Ping followed by login

- **GIVEN** a session sent a status handshake and later a login command
- **WHEN** the stage is read
- **THEN** the stage is `login`

#### Scenario: Stage never decreases

- **GIVEN** a session reached `payload`
- **WHEN** a later event of the same session is a status handshake
- **THEN** the session's stage is still `payload`

### Requirement: First seen, last seen and session count follow the sessions

THE service SHALL report a bot's `firstSeen` as the start of its earliest retained session, `lastSeen` as the latest event time of its sessions, and `sessions` as the number of its retained sessions.

#### Scenario: Last seen moves with a new session

- **GIVEN** a bot was last seen yesterday
- **WHEN** it opens a new session today
- **THEN** `lastSeen` is today's event time

### Requirement: Usernames are kept as the twenty most recent distinct names

THE service SHALL keep the 20 most recent distinct usernames of a bot. The bot list and bot detail SHALL show at most five of them, most recent first.

#### Scenario: Many usernames

- **GIVEN** a bot used 30 different usernames
- **WHEN** the bot is listed
- **THEN** `usernames` has five entries, the five most recent

### Requirement: Passwords are never stored

THE service SHALL NOT store a password. Lanius records only the command name for `login`, `l`, `register` and `reg`. THE ingester SHALL drop any text of those commands, so that no password reaches the store even if Lanius sends one.

#### Scenario: Password in chat-like text

- **GIVEN** a line for `register` carries the text `secret123`
- **WHEN** the line is stored
- **THEN** no stored field contains `secret123`

### Requirement: Text from bots is stored as plain text, truncated

THE service SHALL store text sent by bots as plain text, truncated to 256 characters, with NUL bytes removed. THE service SHALL NOT evaluate, render or fetch any part of it.

#### Scenario: Long text

- **GIVEN** a chat line of 400 characters
- **WHEN** the line is stored
- **THEN** the stored text has 256 characters

#### Scenario: URL in text

- **GIVEN** a chat line contains `https://example.invalid/x`
- **WHEN** the line is stored
- **THEN** the URL is stored as text and no request is made to it

### Requirement: Retention is 365 days, enforced daily

THE service SHALL delete events and sessions that are more than 365 days old, and bot profiles that have no sessions left, once per day. The cutoff SHALL be fixed in the code and not configurable.

#### Scenario: Event at the limit

- **GIVEN** an event that is 364 days old and an event that is 366 days old
- **WHEN** the daily retention job runs
- **THEN** the 364-day event is kept
- **AND** the 366-day event is deleted

#### Scenario: Profile with recent sessions

- **GIVEN** a bot first seen 400 days ago that was seen again yesterday
- **WHEN** the daily retention job runs
- **THEN** the bot profile is kept
- **AND** its `firstSeen` is the start of its earliest retained session

### Requirement: Session end and duration come from the disconnect record

THE service SHALL set a session's `endedAt` to the time of its disconnect record and its `durationMs` to the duration that Lanius reports in that record. A session without a disconnect record SHALL keep both values `null`.

#### Scenario: Disconnect received

- **GIVEN** a session with a handshake at 11:58:00 and a disconnect at 11:58:04 reporting 4120 ms
- **WHEN** the session is stored
- **THEN** `endedAt` is 11:58:04 and `durationMs` is 4120

### Requirement: An operator can suppress an address, which removes it and keeps it out

THE operator SHALL be able to suppress one address with the command `strix suppress <ip> --reason <text>`. The reason SHALL be 1 to 200 characters. In one transaction, THE service SHALL store the address in `suppressed_ips`, delete all events, sessions and the bot row of that address, and report only the number of deleted rows. Running the command again for the same address SHALL change nothing. THE service SHALL NOT offer any public endpoint that adds, removes or lists suppressed addresses.

#### Scenario: Suppression removes stored data

- **GIVEN** a bot at `203.0.113.7` with stored sessions and events
- **WHEN** the operator suppresses `203.0.113.7` with a reason
- **THEN** no event, session or bot row for that address remains
- **AND** `/v1/bots/203.0.113.7` answers 404

#### Scenario: Suppression is repeatable

- **GIVEN** `203.0.113.7` is already suppressed
- **WHEN** the operator runs the command again
- **THEN** the store is unchanged and the command succeeds

#### Scenario: Reason is required

- **WHEN** the operator runs the command without a reason, or with an empty one
- **THEN** the command fails and nothing is deleted

#### Scenario: Invalid address

- **WHEN** the operator runs the command with `203.0.113`
- **THEN** the command fails and nothing is deleted

#### Scenario: No public route

- **WHEN** a client requests a suppression path on the public API
- **THEN** the response status is 404

