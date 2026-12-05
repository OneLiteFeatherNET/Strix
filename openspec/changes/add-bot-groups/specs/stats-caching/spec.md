## MODIFIED Requirements

### Requirement: Bot views are recomputed at most every sixty seconds

THE service SHALL keep each bot list, bot detail, activity and group result for 60 seconds, keyed by the validated path and its sorted query parameters, and SHALL answer repeated requests for the same key from the kept result while it is fresh. A group result SHALL be keyed by its `by`, `sort` and `limit` values after validation, so that two requests with the same values share one entry.

#### Scenario: Same bot list twice within a minute

- **GIVEN** `/v1/bots?stage=login` was computed 20 seconds ago
- **WHEN** a client requests the same URL
- **THEN** the response is the kept result
- **AND** PostgreSQL is not queried

#### Scenario: Different parameters are separate keys

- **GIVEN** `/v1/bots?stage=login` was computed 20 seconds ago
- **WHEN** a client requests `/v1/bots?stage=payload`
- **THEN** PostgreSQL is queried for the new key

#### Scenario: Same group query twice within a minute

- **GIVEN** `/v1/groups?by=asn&sort=bots` was computed 20 seconds ago
- **WHEN** a client requests `/v1/groups?sort=bots&by=asn`
- **THEN** the response is the kept result
- **AND** PostgreSQL is not queried

#### Scenario: Different grouping is a separate key

- **GIVEN** `/v1/groups?by=asn` was computed 20 seconds ago
- **WHEN** a client requests `/v1/groups?by=country`
- **THEN** PostgreSQL is queried for the new key

### Requirement: The bot-view cache is bounded

THE service SHALL hold at most 256 bot-view results, counting bot list, bot detail, activity and group results together. WHEN a new key would exceed that number, THE service SHALL evict the least recently used key.

#### Scenario: Many distinct filters

- **GIVEN** 256 bot-view keys are cached
- **WHEN** a client requests a 257th distinct key
- **THEN** the least recently used key is evicted
- **AND** the evicted key is computed again on its next request
