## ADDED Requirements

### Requirement: The statistics document reports the simulated server

THE service SHALL include in `GET /v1/stats` the field `simulation`, which is either `null` or an object with exactly the keys `playersNow`, `playersPeak`, `points` and `interactions`. The field SHALL be `null` when Mimir has no sample of `lanius_simulated_players` in the requested range.

#### Scenario: Simulation on

- **GIVEN** Mimir has samples of `lanius_simulated_players` in the range and the newest one is 47 at most five minutes old
- **WHEN** a client requests `/v1/stats?range=24h`
- **THEN** the response contains `"simulation"` as an object with the keys `playersNow`, `playersPeak`, `points` and `interactions`
- **AND** `playersNow` is `47`

#### Scenario: Simulation off

- **GIVEN** Mimir has no sample of `lanius_simulated_players` in the range
- **WHEN** a client requests `/v1/stats?range=7d`
- **THEN** the response contains `"simulation": null`
- **AND** the other fields of the document are unchanged

#### Scenario: Simulation switched off during the range

- **GIVEN** Mimir has samples of `lanius_simulated_players` from the first half of the range and none from the second half, the newest of which is older than five minutes
- **WHEN** a client requests `/v1/stats?range=24h`
- **THEN** `simulation` is an object
- **AND** `playersNow` is `null`
- **AND** `playersPeak` is the largest sample of the range

### Requirement: Players are the largest population of one pod

THE service SHALL compute `playersNow`, `playersPeak` and every `points[].players` as the maximum over all pods of `lanius_simulated_players`, using the PromQL `max(...)` aggregation, and SHALL NOT sum the values of the pods.

#### Scenario: Two pods

- **GIVEN** pod A reports 50 fake players and pod B reports 30 at the same time
- **WHEN** a client requests `/v1/stats`
- **THEN** `simulation.playersNow` is `50`

#### Scenario: Query shape

- **GIVEN** the job label is `lanius`
- **WHEN** the statistics are built for any range
- **THEN** every PromQL expression for the simulation contains `max(` over `lanius_simulated_players{job="lanius"}`
- **AND** none of them contains `sum(` over that metric

### Requirement: The current count is the newest sample of the last five minutes

THE service SHALL report `playersNow` as the newest sample of `lanius_simulated_players` of the last five minutes, as an integer, and SHALL report `null` when there is no such sample.

#### Scenario: Newest sample is six minutes old

- **GIVEN** the newest sample of the range is 6 minutes old
- **WHEN** a client requests `/v1/stats`
- **THEN** `simulation.playersNow` is `null`
- **AND** `simulation.playersPeak` is still an integer

### Requirement: The peak is the largest sample of the range

THE service SHALL report `playersPeak` as the largest sample of `lanius_simulated_players` over the requested range, rounded to an integer, and SHALL report `0` when the largest sample is zero.

#### Scenario: Peak over the range

- **GIVEN** the samples of the range reach 98 at their largest
- **WHEN** a client requests `/v1/stats?range=7d`
- **THEN** `simulation.playersPeak` is `98`

### Requirement: The curve follows the steps of series.points

THE service SHALL report `simulation.points` with the same number of entries, the same `t` values and the same step as `series.points`. Each entry SHALL have the keys `t` (RFC 3339, UTC, the start of the bucket) and `players`, the largest sample of the bucket over all pods as an integer. A bucket without any sample SHALL have `players` `null`, and SHALL NOT be reported as `0`.

#### Scenario: Points match the series

- **GIVEN** `range=24h` is requested
- **WHEN** the response is read
- **THEN** `simulation.points` has 25 entries, the same `t` values as `series.points`, and each `players` is an integer or `null`

#### Scenario: Bucket without a sample

- **GIVEN** a bucket of the range in which no pod reported
- **WHEN** the response is read
- **THEN** the `players` of that entry is `null`

### Requirement: Interactions are counted per kind over the range

THE service SHALL report `simulation.interactions` as an array of exactly six objects with the keys `key` and `count`, in the fixed order `mention`, `whisper`, `reply`, `plugins`, `version`, `op_command`. `count` SHALL be the increase of `lanius_simulation_interactions_total` over the requested range, summed over all pods and rounded to the nearest integer. A kind without an increase SHALL have `count` `0`.

#### Scenario: All six kinds present

- **GIVEN** `mention` increased by 12 and `whisper` by 3 in the range, and no other kind was counted
- **WHEN** a client requests `/v1/stats?range=7d`
- **THEN** `simulation.interactions` is `[{"key":"mention","count":12},{"key":"whisper","count":3},{"key":"reply","count":0},{"key":"plugins","count":0},{"key":"version","count":0},{"key":"op_command","count":0}]`

#### Scenario: Increase is rounded

- **GIVEN** the increase of `reply` in the range is 2.6
- **WHEN** a client requests `/v1/stats`
- **THEN** the `reply` entry has `count` `3`

#### Scenario: Unknown kind is ignored

- **GIVEN** Mimir reports a sample of `kind` `"other"`
- **WHEN** a client requests `/v1/stats`
- **THEN** the array still has exactly six entries in the fixed order
- **AND** no entry has the key `other`

### Requirement: Simulation figures carry no names or text

THE service SHALL report in `simulation` only the numbers and keys listed in this capability. Fake player names, chat text, addresses and session identifiers SHALL NOT appear in any part of the response.

#### Scenario: Only the contract keys

- **GIVEN** any state of Mimir with the simulation on
- **WHEN** a client requests `/v1/stats`
- **THEN** the object `simulation` contains no key other than `playersNow`, `playersPeak`, `points` and `interactions`
- **AND** the object `simulation.points[]` contains no key other than `t` and `players`

### Requirement: A failed simulation query fails the statistics document

WHEN a Mimir query for the simulation fails, THE service SHALL fail the statistics build as it does for the totals and the series. THE service SHALL NOT report `simulation` as `null` for a failed query. The handler then serves the last good document of the range, or answers 503 when there is none.

#### Scenario: Mimir fails with a last good document

- **GIVEN** a document for `range=7d` was built 6 minutes ago
- **WHEN** the simulation query of the next build fails
- **THEN** the response has status 200 and the `generatedAt` of the last good document

#### Scenario: Mimir fails with nothing known

- **GIVEN** no document for `range=30d` has ever been built
- **WHEN** the simulation query fails
- **THEN** the response has status 503
- **AND** the body is `{"error": "statistics are temporarily unavailable"}`
- **AND** the response carries `Cache-Control: no-store`

### Requirement: The simulation is part of the cached statistics

THE service SHALL keep the simulation figures in the statistics document of each range for five minutes, as the other figures of `GET /v1/stats`, and SHALL NOT query Mimir for the simulation again while that document is fresh.

#### Scenario: Repeated request inside five minutes

- **GIVEN** `range=24h` was built 4 minutes ago
- **WHEN** a client requests `/v1/stats?range=24h`
- **THEN** Mimir is not queried for the simulation
- **AND** the response has the same `generatedAt` as the earlier response
