## ADDED Requirements

### Requirement: Each range is recomputed at most every five minutes

THE service SHALL keep the result for each range for five minutes and SHALL answer every request for that range from the kept result while it is fresh.

#### Scenario: Repeated requests within five minutes

- **GIVEN** the 7-day result was computed two minutes ago
- **WHEN** a client requests `range=7d`
- **THEN** the response is the kept result
- **AND** the stores are not queried

#### Scenario: Request after five minutes

- **GIVEN** the 7-day result is six minutes old
- **WHEN** a client requests `range=7d`
- **THEN** the figures are recomputed from the stores before the response is sent

### Requirement: Concurrent requests share one computation

WHILE a computation for a range is running, THE service SHALL make concurrent requests for the same range wait for that computation rather than start another one.

#### Scenario: Burst of requests on an empty cache

- **GIVEN** no result exists for `24h`
- **WHEN** fifty clients request `range=24h` at the same moment
- **THEN** the stores are queried once for that range
- **AND** all fifty clients receive the same result

### Requirement: Stale results are served when a refresh fails

IF recomputing a range fails, THEN THE service SHALL serve the last good result for that range, with its original `generatedAt`, and SHALL NOT cache the failure.

#### Scenario: Store outage after a good result

- **GIVEN** the 30-day result was computed an hour ago and the store is now unreachable
- **WHEN** a client requests `range=30d`
- **THEN** the response is the hour-old result with its original `generatedAt`
- **AND** the next request tries the stores again

### Requirement: Service unavailable when nothing is known

IF recomputing a range fails and no result has ever been computed for that range, THEN THE service SHALL answer 503 with a JSON error body. THE service SHALL NOT answer 200 with empty or zero figures in that case.

#### Scenario: Cold start during an outage

- **GIVEN** the service has just started and the stores are unreachable
- **WHEN** a client requests `range=7d`
- **THEN** the response status is 503
- **AND** the body is a JSON error object
- **AND** no zero-valued statistics are returned
