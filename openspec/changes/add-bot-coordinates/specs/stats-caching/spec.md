## ADDED Requirements

### Requirement: Map results are recomputed at most every five minutes

THE service SHALL keep each `GET /v1/map` result for five minutes, keyed by the validated `range`, and SHALL answer repeated requests for the same key from the kept result while it is fresh. Successful responses SHALL carry `Cache-Control: public, max-age=300`.

#### Scenario: Repeated request inside the window

- **GIVEN** `GET /v1/map?range=24h` was answered at time T
- **WHEN** the same request is made at T plus 4 minutes
- **THEN** the store is not called again
- **AND** the response has the same `generatedAt` as the first

#### Scenario: Request after the window

- **WHEN** the same request is made at T plus 5 minutes and 1 second
- **THEN** the store is called again

### Requirement: Map computations share one store call per key

WHILE a computation for one `range` is in flight, THE service SHALL NOT start a second computation for the same `range`; concurrent requests SHALL receive the result of that computation.

#### Scenario: Concurrent requests

- **GIVEN** a computation for `range=7d` is blocked in the store
- **WHEN** five requests for `range=7d` arrive
- **THEN** the store is called once
- **AND** all five receive the same result after the computation completes

### Requirement: The map cache is bounded and serves stale results on failure

THE service SHALL hold at most three map results, one per `range`. WHEN a refresh fails and a last good result exists, THE service SHALL serve that result with its original `generatedAt`. WHEN a refresh fails and no last good result exists, THE service SHALL answer 503. Errors SHALL NOT be cached.

#### Scenario: Stale map on failure

- **GIVEN** a last good result for `range=24h` generated at T
- **WHEN** the refresh at T plus 6 minutes fails
- **THEN** the response has status 200 and the `generatedAt` of T

#### Scenario: Nothing known

- **GIVEN** no map result has ever been computed
- **WHEN** the first computation fails
- **THEN** the response status is 503
