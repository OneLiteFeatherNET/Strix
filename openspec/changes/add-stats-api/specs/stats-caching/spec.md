## ADDED Requirements

### Requirement: Statistics are recomputed at most every five minutes

THE service SHALL keep the statistics result for each range for five minutes and SHALL answer every request for that range from the kept result while it is fresh.

#### Scenario: Repeated requests within five minutes

- **GIVEN** the 7-day result was computed two minutes ago
- **WHEN** a client requests `range=7d`
- **THEN** the response is the kept result
- **AND** the stores are not queried

#### Scenario: Request after five minutes

- **GIVEN** the 7-day result is six minutes old
- **WHEN** a client requests `range=7d`
- **THEN** the figures are recomputed from the stores before the response is sent

### Requirement: Bot views are recomputed at most every sixty seconds

THE service SHALL keep each bot list, bot detail and activity result for 60 seconds, keyed by the validated path and its sorted query parameters, and SHALL answer repeated requests for the same key from the kept result while it is fresh.

#### Scenario: Same bot list twice within a minute

- **GIVEN** `/v1/bots?stage=login` was computed 20 seconds ago
- **WHEN** a client requests the same URL
- **THEN** the response is the kept result
- **AND** PostgreSQL is not queried

#### Scenario: Different parameters are separate keys

- **GIVEN** `/v1/bots?stage=login` was computed 20 seconds ago
- **WHEN** a client requests `/v1/bots?stage=payload`
- **THEN** PostgreSQL is queried for the new key

### Requirement: Concurrent requests share one computation

WHILE a computation for a key is running, THE service SHALL make concurrent requests for that key wait for that computation rather than start another one.

#### Scenario: Burst of requests on an empty cache

- **GIVEN** no result exists for `24h`
- **WHEN** fifty clients request `range=24h` at the same moment
- **THEN** the stores are queried once for that range
- **AND** all fifty clients receive the same result

### Requirement: The bot-view cache is bounded

THE service SHALL hold at most 256 bot-view results. WHEN a new key would exceed that number, THE service SHALL evict the least recently used key.

#### Scenario: Many distinct filters

- **GIVEN** 256 bot-view keys are cached
- **WHEN** a client requests a 257th distinct key
- **THEN** the least recently used key is evicted
- **AND** the evicted key is computed again on its next request

### Requirement: Errors are never cached

THE service SHALL NOT store a result for a 400 or 404 response, and SHALL NOT store a failed computation.

#### Scenario: Unknown address requested repeatedly

- **GIVEN** `/v1/bots/198.51.100.9` returned 404
- **WHEN** the same address is requested again after the store has data for it
- **THEN** the store is queried again and the new result is served

### Requirement: Stale results are served when a refresh fails

IF recomputing a key fails, THEN THE service SHALL serve the last good result for that key, with its original `generatedAt`, and SHALL NOT cache the failure. THE service SHALL NOT start another computation for the same key sooner than 30 seconds after the failure.

#### Scenario: Store outage after a good result

- **GIVEN** the 30-day result was computed an hour ago and the store is now unreachable
- **WHEN** a client requests `range=30d`
- **THEN** the response is the hour-old result with its original `generatedAt`

#### Scenario: Retry after backoff

- **GIVEN** a computation failed 10 seconds ago
- **WHEN** a client requests the same key
- **THEN** no new computation starts
- **AND** when 30 seconds have passed, the next request starts a new computation

### Requirement: Service unavailable when nothing is known

IF recomputing a key fails and no result has ever been computed for that key, THEN THE service SHALL answer 503 with a JSON error body. THE service SHALL NOT answer 200 with empty or zero figures in that case.

#### Scenario: Cold start during an outage

- **GIVEN** the service has just started and the stores are unreachable
- **WHEN** a client requests `range=7d`
- **THEN** the response status is 503
- **AND** the body is a JSON error object
- **AND** no zero-valued statistics are returned
