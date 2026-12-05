## MODIFIED Requirements

### Requirement: Events are copied from Loki on a fixed interval

THE ingester SHALL poll Loki for the honeypot's event records every `STRIX_INGEST_INTERVAL` and copy them into PostgreSQL. The default interval SHALL be 5 seconds. IF `STRIX_INGEST_INTERVAL` is below 2 seconds or above 60 seconds, THEN THE service SHALL refuse to start and the error SHALL name the variable. The ingester SHALL query Loki for the stream selected by `STRIX_JOB` in forward direction, ending 10 seconds before the current time.

#### Scenario: New event becomes visible

- **GIVEN** the ingester is running with the default interval and Loki holds a new event
- **WHEN** the event is written to Loki
- **THEN** the event is stored within one polling interval plus 10 seconds plus the time that Loki needs to make the event queryable

#### Scenario: Interval below the minimum

- **WHEN** the service starts with `STRIX_INGEST_INTERVAL=1s`
- **THEN** the service refuses to start
- **AND** the error names `STRIX_INGEST_INTERVAL`

#### Scenario: Interval above the maximum

- **WHEN** the service starts with `STRIX_INGEST_INTERVAL=5m`
- **THEN** the service refuses to start
- **AND** the error names `STRIX_INGEST_INTERVAL`
