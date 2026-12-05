## ADDED Requirements

### Requirement: Liveness reports that the process runs

THE service SHALL answer `GET /healthz` with status 200 while its process is running and able to serve HTTP, independent of the state of the stores.

#### Scenario: Stores are down

- **GIVEN** Mimir and Loki are unreachable
- **WHEN** the liveness endpoint is requested
- **THEN** the response status is 200

### Requirement: Readiness requires a valid configuration

THE service SHALL answer `GET /readyz` with status 200 only after its configuration has been validated successfully, and with status 503 before that.

#### Scenario: Valid configuration

- **GIVEN** every required setting is present and well-formed
- **WHEN** the readiness endpoint is requested after start-up
- **THEN** the response status is 200

#### Scenario: Configuration not yet validated

- **GIVEN** the service is still starting
- **WHEN** the readiness endpoint is requested
- **THEN** the response status is 503

### Requirement: Invalid configuration stops the service with a clear message

IF a required setting is missing or malformed, THEN THE service SHALL NOT serve statistics, SHALL NOT become ready, and SHALL log the name of the setting that is wrong. THE service SHALL NOT print the value of any secret or credential in that message.

#### Scenario: Malformed store address

- **GIVEN** the address of the metrics store is not a valid URL
- **WHEN** the service starts
- **THEN** the log names the metrics-store setting as invalid
- **AND** the log contains no credential value
- **AND** the readiness endpoint does not return 200

### Requirement: Readiness does not depend on the stores

THE service SHALL NOT fail readiness because a store is temporarily unreachable, so that a store outage does not cause the service to be taken out of rotation. Store outages are handled by the caching rules.

#### Scenario: Store outage after start-up

- **GIVEN** the configuration was valid at start-up
- **WHEN** Loki becomes unreachable
- **THEN** the readiness endpoint still returns 200
