## ADDED Requirements

### Requirement: Locations come from a database in the image, never from the network at runtime

THE service SHALL look up an approximate location for a bot address in the DB-IP City Lite database file that the container image contains. THE service SHALL NOT make a network request to look up a location.

#### Scenario: Ingestion without network

- **GIVEN** the database file is present and the network is unreachable
- **WHEN** an event of a new bot address is ingested
- **THEN** the bot row receives its coordinates from the file
- **AND** the ingestion of the batch completes

#### Scenario: A missing database file stops the start

- **GIVEN** `STRIX_GEOIP_CITY_PATH` is set to a path that does not exist
- **WHEN** the service starts
- **THEN** the service stops with an error that names the variable and the path

#### Scenario: The lookup is disabled

- **GIVEN** `STRIX_GEOIP_CITY_PATH` is empty
- **WHEN** a bot address is ingested
- **THEN** the bot row keeps `lat` and `lon` null
- **AND** the service logs one warning at startup

### Requirement: Coordinates are rounded to one decimal place

THE service SHALL round latitude and longitude half away from zero to one decimal place, in WGS84 degrees, before it stores them. THE service SHALL NOT store or publish a value with more decimal places.

#### Scenario: Rounding

- **GIVEN** the database entry of an address is latitude `60.2349` and longitude `24.9051`
- **WHEN** the bot is stored
- **THEN** `lat` is `60.2` and `lon` is `24.9`

#### Scenario: Rounding of a negative value

- **GIVEN** the database entry has longitude `-0.05`
- **WHEN** the bot is stored
- **THEN** `lon` is `-0.1`

#### Scenario: Rounding at the pole

- **GIVEN** the database entry has latitude `89.96`
- **WHEN** the bot is stored
- **THEN** `lat` is `90` and is within the range [-90, 90]

### Requirement: Only the rounded coordinates and the build time are stored from the database

THE service SHALL store from the database only the rounded latitude, the rounded longitude and the build time of the database that produced them. THE service SHALL NOT store or publish a city name, a region, a postal code, an accuracy radius or any other field of the database.

#### Scenario: No city name is stored

- **GIVEN** the database entry of an address names a city and a region
- **WHEN** the bot is stored
- **THEN** no column of the bot row or of any other table holds that city or region name

### Requirement: A missing database entry gives null coordinates

WHEN the database has no entry for an address, THE service SHALL store `lat` and `lon` as null and SHALL store the build time of the database in `coords_built_at`.

#### Scenario: Address without an entry

- **GIVEN** the database has no entry for `198.51.100.9`
- **WHEN** the bot is stored with the database build `2026-12-01T00:00:00Z`
- **THEN** `lat` and `lon` are null
- **AND** `coords_built_at` is `2026-12-01T00:00:00Z`

#### Scenario: No second lookup for the same build

- **GIVEN** the bot of the previous scenario
- **WHEN** the backfill runs with the same database build
- **THEN** the bot is not selected

### Requirement: Coordinates are set on first sight and replaced only by a newer database build

WHEN an address is ingested for the first time, THE service SHALL set its coordinates. WHEN an address is ingested again, THE service SHALL replace its coordinates only if the build time of the current database is later than the stored `coords_built_at`.

#### Scenario: Newer database replaces the coordinates

- **GIVEN** bot `203.0.113.7` stored with `lat` `52.5`, `lon` `13.4` and `coords_built_at` `2026-11-01T00:00:00Z`
- **WHEN** the address is ingested with a database built `2026-12-01T00:00:00Z` that places it at `lat` `48.1`, `lon` `11.6`
- **THEN** the bot has `lat` `48.1` and `lon` `11.6`
- **AND** `coords_built_at` is `2026-12-01T00:00:00Z`

#### Scenario: The same database keeps the coordinates

- **GIVEN** bot `203.0.113.7` stored with `lat` `52.5` and `coords_built_at` `2026-12-01T00:00:00Z`
- **WHEN** the address is ingested again with the same database build and a different location
- **THEN** the bot keeps `lat` `52.5`

### Requirement: Existing bots are backfilled in bounded batches under the leader lock

WHILE the instance holds the leader lock, THE service SHALL select bots whose `coords_built_at` is null or earlier than the build time of the running database, excluding suppressed addresses, ordered by address and limited to `STRIX_GEO_BACKFILL_BATCH` bots per run. THE service SHALL set the coordinates of the selected bots in one transaction per run.

#### Scenario: One run is bounded

- **GIVEN** 1 200 bots without coordinates and a batch size of 500
- **WHEN** one backfill run executes
- **THEN** at most 500 bots are updated
- **AND** the next run continues with the next bots in address order

#### Scenario: Suppressed addresses are skipped

- **GIVEN** bot `203.0.113.7` is suppressed
- **WHEN** the backfill runs
- **THEN** no row is selected for `203.0.113.7`

#### Scenario: Backfill needs the leader lock

- **GIVEN** another instance holds the leader lock
- **WHEN** this instance reaches the backfill step
- **THEN** it updates no bot

#### Scenario: Backfill is idempotent

- **GIVEN** every bot has `coords_built_at` equal to the running build
- **WHEN** the backfill runs
- **THEN** no bot is updated

### Requirement: The batch size is bounded

THE service SHALL accept `STRIX_GEO_BACKFILL_BATCH` as an integer from 1 to 5000 with the default 500. Any other value SHALL stop the start with an error that names the variable.

#### Scenario: Out of range

- **WHEN** `STRIX_GEO_BACKFILL_BATCH` is `0`
- **THEN** the start fails with an error that names `STRIX_GEO_BACKFILL_BATCH`

### Requirement: Coordinates appear in the bot views and the activity feed

THE service SHALL include `lat` and `lon` in each bot list row, in the bot detail, in each item of `GET /v1/activity` and in each activity stream event. Both fields SHALL be JSON numbers with at most one decimal place, or null together. Latitude SHALL be in [-90, 90] and longitude in [-180, 180]. No other field of these responses SHALL change.

#### Scenario: Bot list row with coordinates

- **GIVEN** bot `203.0.113.7` with `lat` `60.2` and `lon` `24.9`
- **WHEN** a client requests `GET /v1/bots`
- **THEN** the row for `203.0.113.7` has `"lat": 60.2` and `"lon": 24.9`

#### Scenario: Whole degree is written without a decimal

- **GIVEN** bot `198.51.100.9` with `lat` `60.0`
- **WHEN** a client requests its detail
- **THEN** `lat` is written as `60`

#### Scenario: Bot without coordinates

- **GIVEN** bot `198.51.100.9` with null coordinates
- **WHEN** a client requests `GET /v1/bots/198.51.100.9`
- **THEN** `lat` and `lon` are both `null`

### Requirement: Coordinates never appear in logs or metric labels

THE service SHALL NOT write a latitude or a longitude into a log line, an error message, a trace attribute or a Prometheus label, and SHALL NOT use a coordinate as a label of any metric.

#### Scenario: Log lines of the backfill

- **GIVEN** a backfill run that updates bots
- **WHEN** its log lines are captured through a test appender
- **THEN** no captured line contains a latitude or longitude value

### Requirement: Backfill does not publish activity

THE service SHALL NOT publish an activity stream event for a coordinate change made by the backfill or by a newer database build.

#### Scenario: Backfill is silent for the stream

- **GIVEN** a subscriber of the activity stream
- **WHEN** the backfill updates the coordinates of a bot
- **THEN** the subscriber receives no event for that bot
