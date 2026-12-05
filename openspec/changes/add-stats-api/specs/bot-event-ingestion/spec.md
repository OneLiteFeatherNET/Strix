## ADDED Requirements

### Requirement: Events are copied from Loki on a fixed interval

THE ingester SHALL poll Loki for the honeypot's event records every `STRIX_INGEST_INTERVAL` (default 30 seconds) and copy them into PostgreSQL. The ingester SHALL query Loki for the stream selected by `STRIX_JOB` in forward direction, ending 10 seconds before the current time.

#### Scenario: New event becomes visible

- **GIVEN** the ingester is running and Loki holds a new event
- **WHEN** the event is written to Loki
- **THEN** the event is stored within two polling intervals plus 10 seconds

### Requirement: The position is persisted with the data it belongs to

THE ingester SHALL store its position in PostgreSQL in the same transaction as the rows it has read, so that a restart continues exactly after the last committed batch.

#### Scenario: Restart in the middle of a backlog

- **GIVEN** the ingester committed batches up to a position and then stopped
- **WHEN** a new ingester starts
- **THEN** it reads from the stored position, not from the beginning of Loki's retention

#### Scenario: Failed write keeps the position

- **GIVEN** a batch fails to commit
- **WHEN** the next cycle runs
- **THEN** the same lines are read again
- **AND** the stored position is unchanged by the failed attempt

### Requirement: Ingestion is idempotent

THE ingester SHALL store each event once. Each event SHALL have a dedup key computed from its timestamp, session identifier, event name and attributes. Lines read again, because of the overlap or a retry, SHALL NOT create duplicate rows.

#### Scenario: Overlap re-read

- **GIVEN** the position moves to 60 seconds before the newest line read
- **WHEN** the next cycle reads those lines again
- **THEN** no event is stored twice

#### Scenario: Identical lines in one batch

- **GIVEN** a batch contains the same line twice
- **WHEN** the batch is committed
- **THEN** the event is stored once

### Requirement: Only one replica ingests at a time

THE ingester SHALL run only on the replica that holds a PostgreSQL advisory lock with a fixed key. A replica that does not hold the lock SHALL NOT query Loki and SHALL try again on its next cycle. The API SHALL be served by every replica.

#### Scenario: Two replicas start

- **GIVEN** two replicas start at the same time
- **WHEN** both run their first cycle
- **THEN** exactly one of them queries Loki

#### Scenario: Leader crashes

- **GIVEN** the replica holding the lock stops without releasing it
- **WHEN** the database closes that replica's connection
- **THEN** the other replica acquires the lock on its next cycle
- **AND** it resumes from the stored position without duplicates

### Requirement: Outages do not lose events while Loki still holds them

IF Loki is unreachable, THEN THE ingester SHALL keep its position, retry with a backoff that grows up to five minutes, and resume from the position when Loki answers again. IF PostgreSQL is unreachable, THEN THE ingester SHALL keep its position and retry on the next cycle.

#### Scenario: Loki outage shorter than its retention

- **GIVEN** Loki refuses connections for two hours
- **WHEN** Loki answers again
- **THEN** the ingester copies the events written during the outage

#### Scenario: Outage longer than Loki's retention

- **GIVEN** the ingester was unable to read for longer than seven days
- **WHEN** the ingester resumes
- **THEN** events that Loki has dropped are not recovered
- **AND** the ingester logs an error once its position is more than one hour behind

### Requirement: Each cycle reads a bounded number of lines

THE ingester SHALL request at most 5000 lines per Loki request and at most 20 requests per cycle. WHEN the cap is reached and more lines exist, THE ingester SHALL start the next cycle immediately.

#### Scenario: Large backlog

- **GIVEN** Loki holds 120 000 unread lines
- **WHEN** the ingester runs
- **THEN** no cycle issues more than 20 requests of 5000 lines
- **AND** the backlog is copied over consecutive cycles

### Requirement: Lines that do not match the data model are skipped

THE ingester SHALL skip a line whose event name is not one of `handshake`, `login`, `client_brand`, `chat`, `command`, `payload` and `disconnect`, and a line whose client address does not parse as an IP address. Skipped lines SHALL be counted in the log by reason, and their content SHALL NOT be logged.

#### Scenario: Unknown event name

- **WHEN** a line has an event name that is not in the list
- **THEN** no row is written for it
- **AND** the skipped count for that reason increases by one

#### Scenario: Invalid client address

- **WHEN** a line has a client address `not-an-ip`
- **THEN** no row is written for it

### Requirement: Stored text follows the profile rules

THE ingester SHALL store text from bots as defined in the bot-profiles capability: truncated to 256 characters, without NUL bytes, and dropped for login, `l`, `register` and `reg` commands.

#### Scenario: Password text dropped

- **GIVEN** a line for a `login` command carries text
- **WHEN** the line is stored
- **THEN** the stored text is empty

### Requirement: Events from suppressed addresses are skipped

THE ingester SHALL NOT write any row for an address that is in `suppressed_ips`. Each batch SHALL check its addresses against that table inside its write transaction, under a shared table lock, so that a suppression committed during a batch is never undone by that batch.

#### Scenario: Line from a suppressed address

- **GIVEN** `203.0.113.7` is suppressed
- **WHEN** Loki returns a handshake from that address
- **THEN** no row is written for it
- **AND** the skipped count for reason `suppressed` increases by one

#### Scenario: Suppression during a batch

- **GIVEN** a batch containing lines from `203.0.113.7` is being written
- **WHEN** the operator suppresses `203.0.113.7` in the meantime
- **THEN** either the batch is committed before the suppression and the operator's delete removes its rows, or the batch sees the suppression and writes nothing for it
