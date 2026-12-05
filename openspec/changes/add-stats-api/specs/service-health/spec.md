## ADDED Requirements

### Requirement: Liveness reports that the process runs

THE service SHALL answer `GET /healthz` with status 200 while its process is running and able to serve HTTP, independent of the state of the stores.

#### Scenario: Stores are down

- **GIVEN** Mimir, Loki and PostgreSQL are unreachable
- **WHEN** the liveness endpoint is requested
- **THEN** the response status is 200

### Requirement: Readiness requires a valid configuration and a migrated schema

THE service SHALL answer `GET /readyz` with status 200 only after its configuration has been validated successfully and its database schema has been migrated to the version the binary expects, and with status 503 before that.

#### Scenario: Valid configuration and schema

- **GIVEN** every required setting is present and well-formed, and the schema is current
- **WHEN** the readiness endpoint is requested after start-up
- **THEN** the response status is 200

#### Scenario: Configuration not yet validated

- **GIVEN** the service is still starting
- **WHEN** the readiness endpoint is requested
- **THEN** the response status is 503

#### Scenario: Database not reachable at start-up

- **GIVEN** the configuration is valid and PostgreSQL refuses connections at start-up
- **WHEN** the readiness endpoint is requested
- **THEN** the response status is 503
- **AND** the service retries the migrations until PostgreSQL answers

### Requirement: Invalid configuration stops the service with a clear message

IF a required setting is missing or malformed, THEN THE service SHALL NOT serve statistics, SHALL NOT become ready, and SHALL log the name of the setting that is wrong. THE service SHALL NOT print the value of any secret or credential in that message, including the database URL.

#### Scenario: Malformed store address

- **GIVEN** the address of the metrics store is not a valid URL
- **WHEN** the service starts
- **THEN** the log names the metrics-store setting as invalid
- **AND** the log contains no credential value
- **AND** the readiness endpoint does not return 200

#### Scenario: Malformed database URL

- **GIVEN** `STRIX_DATABASE_URL` is set to a value with an invalid scheme
- **WHEN** the service starts
- **THEN** the log names `STRIX_DATABASE_URL` as invalid
- **AND** the log contains neither the value nor any part of it

### Requirement: Readiness does not depend on the stores after start-up

ONCE the service is ready, THE service SHALL keep answering 200 on `GET /readyz` while a store is temporarily unreachable, so that a store outage does not cause the service to be taken out of rotation. Store outages are handled by the caching and ingestion rules.

#### Scenario: Store outage after start-up

- **GIVEN** the configuration was valid at start-up and the service is ready
- **WHEN** Loki becomes unreachable
- **THEN** the readiness endpoint still returns 200
