## ADDED Requirements

### Requirement: The ingester notifies changed bots after each committed batch

THE ingester SHALL send `pg_notify('strix_bots', <address>)` once per distinct bot address stored in a batch, inside the transaction that stores the batch. A notification SHALL be delivered only if that transaction commits.

#### Scenario: Batch with two sessions of one bot

- **GIVEN** a batch stores two sessions for the address `203.0.113.7`
- **WHEN** the batch is committed
- **THEN** exactly one notification `strix_bots` with the payload `203.0.113.7` is sent

#### Scenario: Rolled-back batch

- **GIVEN** a batch fails before its commit
- **WHEN** the transaction is rolled back
- **THEN** no notification for that batch is delivered

### Requirement: Every replica listens on one dedicated connection

EACH replica SHALL hold one connection that runs `LISTEN strix_bots` for its whole lifetime, outside the transaction mode of the connection pool. THE replica SHALL NOT share that connection with queries.

#### Scenario: Replica start

- **WHEN** a replica starts
- **THEN** it opens one connection and runs `LISTEN strix_bots` on it

### Requirement: Changed bots are loaded once per notification batch

WHEN a replica receives notifications, THE replica SHALL collect the addresses received, remove duplicates, and load the current bot list items for up to 500 of them in one query. Addresses beyond 500 SHALL be loaded in the next query. Addresses that are suppressed or have no session SHALL load no item.

#### Scenario: Burst of notifications

- **GIVEN** a replica receives 700 notifications for 650 distinct addresses within one poll cycle
- **WHEN** it loads the changed bots
- **THEN** it runs two queries, one with 500 addresses and one with 150
- **AND** each address is loaded at most once per query

#### Scenario: Suppressed address

- **GIVEN** a notification arrives for a suppressed address
- **WHEN** the replica loads the changed bots
- **THEN** no item is loaded for it and no event is sent

### Requirement: Loaded items reach every local stream

THE replica SHALL hand each loaded item to the broker, which SHALL apply the coalescing and the slow-subscriber rules of `bot-activity-stream` to every local stream.

#### Scenario: Two replicas, one stream each

- **GIVEN** a stream is open on replica A and another on replica B
- **WHEN** the ingester on replica A commits a batch for one bot
- **THEN** both streams receive the bot's event

### Requirement: A lost listener closes the streams of its replica

IF the listener connection of a replica is lost, THEN THE replica SHALL close all of its open streams, so that the clients reconnect and reload the list, and SHALL reconnect the listener with a backoff that grows up to 30 seconds. THE replica SHALL NOT attempt to replay notifications sent during the gap.

#### Scenario: Database restart

- **GIVEN** a replica has two open streams
- **WHEN** the listener connection is lost
- **THEN** both streams are closed
- **AND** the listener reconnects and runs `LISTEN strix_bots` again
