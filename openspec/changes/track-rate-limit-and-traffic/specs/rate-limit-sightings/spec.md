## ADDED Requirements

### Requirement: The rate-limited sources are read from the firewall alias every 60 seconds

WHEN an OPNsense URL is configured, THE service SHALL read the contents of the alias `lanius_abuse` from the OPNsense API every `STRIX_OPNSENSE_POLL_INTERVAL` seconds, which defaults to 60, and SHALL NOT read it more often than the configured interval.

#### Scenario: One poll per interval

- **GIVEN** the poll interval is 60 seconds and the replica holds the ingestion lock
- **WHEN** 180 seconds of fake time pass
- **THEN** the service has read the alias three times

#### Scenario: Disabled without a URL

- **GIVEN** `STRIX_OPNSENSE_URL` is not set
- **WHEN** the service starts
- **THEN** it makes no request to any firewall and `/v1/stats` reports `rateLimitedSources` as `0`

### Requirement: Only the ingestion leader polls

THE service SHALL poll the firewall only on the replica that holds the ingestion lock. A replica that does not hold the lock SHALL NOT poll, and a replica that loses the lock SHALL stop polling.

#### Scenario: A standby replica does not poll

- **GIVEN** another replica holds the ingestion lock
- **WHEN** the poll interval passes
- **THEN** this replica makes no request to the firewall

### Requirement: Entries and exits are recorded per stay in the table

THE service SHALL keep a history of stays: one row per address and stay, with `first_seen` (the poll time of the first poll that saw the entry), `last_seen` (the poll time of the latest poll that saw it) and `left_at` (the poll time of the first successful poll that did not see it, empty while the entry is in the table). An address has at most one open stay.

#### Scenario: A new entry opens a stay

- **GIVEN** `203.0.113.7` was not in the table at the previous poll
- **WHEN** a successful poll at time T lists it
- **THEN** the history has a row for `203.0.113.7` with `first_seen` and `last_seen` equal to T and no `left_at`

#### Scenario: An entry that stays moves only last seen

- **GIVEN** an open stay of `203.0.113.7` that started at T0
- **WHEN** a successful poll at T1 lists it again
- **THEN** the row keeps `first_seen` T0, `last_seen` becomes T1, and no new row is created

#### Scenario: An exit closes the stay

- **GIVEN** an open stay of `203.0.113.7`
- **WHEN** a successful poll does not list it
- **THEN** the row gets `left_at` equal to that poll's time

#### Scenario: Re-entry opens a new stay

- **GIVEN** a closed stay of `203.0.113.7`
- **WHEN** a later successful poll lists it again
- **THEN** a second row is created and the closed row is unchanged

#### Scenario: An empty table closes every stay

- **GIVEN** three open stays
- **WHEN** a successful poll returns an empty table
- **THEN** all three rows get `left_at`

### Requirement: A failed poll changes nothing

THE service SHALL NOT open, move or close any stay when a poll fails. A failure is an HTTP error, a timeout, an unknown alias, an unparsable response or a missing `rows` array.

#### Scenario: Timeout keeps open stays

- **GIVEN** three open stays
- **WHEN** a poll times out
- **THEN** the three rows are unchanged, and the failure is logged and counted

#### Scenario: Unauthorized keeps open stays

- **GIVEN** three open stays
- **WHEN** a poll returns HTTP 401
- **THEN** the three rows are unchanged and no error text contains the API secret

### Requirement: Networks in the table are skipped

THE service SHALL skip entries that are not single host addresses, count them in a log line, and not treat them as failures.

#### Scenario: A network entry

- **GIVEN** the table lists `203.0.113.0/24` and `198.51.100.9`
- **WHEN** the poll is stored
- **THEN** only `198.51.100.9` gets a stay

### Requirement: Suppressed addresses never enter the history

THE service SHALL NOT write a stay for an address that is in `suppressed_ips`. Suppressing an address SHALL delete its stays in the same transaction as its bot rows.

#### Scenario: Suppressed address is listed

- **GIVEN** `198.51.100.9` is suppressed
- **WHEN** a successful poll lists it
- **THEN** no row is written for it and `rateLimitedSources` does not count it

#### Scenario: Suppression deletes existing stays

- **GIVEN** `198.51.100.9` has an open stay
- **WHEN** an operator suppresses it
- **THEN** its stays are gone after the same commit that removes its bot rows

### Requirement: Stays are kept for the retention window

THE service SHALL delete stays whose `COALESCE(left_at, last_seen)` is older than 365 days, in the daily retention sweep.

#### Scenario: Old stay is removed

- **GIVEN** a closed stay that ended 366 days ago
- **WHEN** the retention sweep runs
- **THEN** the stay is deleted and a stay that ended 30 days ago is kept

### Requirement: Poll failures are logged and counted, and the API keeps answering

THE service SHALL log each failed poll with the alias name and the failure class, SHALL count failures and successes in the metric `strix_opnsense_polls_total`, and SHALL keep serving every API endpoint from the last stored state while the firewall is unavailable.

#### Scenario: Firewall down

- **GIVEN** the firewall is unreachable for ten polls
- **WHEN** a client requests `/v1/bots`
- **THEN** the response is 200 with the stored rate-limit state, and `strix_opnsense_polls_total{result="error"}` has increased by ten

### Requirement: Secrets and credentials never appear in output

THE service SHALL NOT log, return or expose in metrics the API key, the API secret or the firewall URL with user information. Configuration errors name the variable, not its value.

#### Scenario: Startup with a missing secret

- **GIVEN** the URL is set and `STRIX_OPNSENSE_API_SECRET` is empty
- **WHEN** the service starts
- **THEN** it exits with an error that names `STRIX_OPNSENSE_API_SECRET` and does not contain the key

### Requirement: The API client verifies the firewall certificate by default

THE service SHALL verify the TLS certificate of the firewall. It SHALL trust the CA file of `STRIX_OPNSENSE_CA_FILE` when set, and the system trust store otherwise. It SHALL skip verification only when `STRIX_OPNSENSE_INSECURE_SKIP_VERIFY` is `true`, and then it SHALL log a warning at startup.

#### Scenario: Self-signed certificate without a CA file

- **GIVEN** the firewall presents a certificate from an unknown CA and no CA file is set
- **WHEN** the service polls
- **THEN** the poll fails and is counted as an error

### Requirement: Metric exposition is internal

THE service SHALL serve `GET /metrics` on the internal listener only, next to `/healthz` and `/readyz`, and the public route SHALL NOT publish it. The metric series are `strix_opnsense_polls_total{result}`, `strix_opnsense_last_success_timestamp_seconds` and `strix_rate_limited_sources`.

#### Scenario: Last success

- **GIVEN** a successful poll at time T
- **WHEN** `/metrics` is read
- **THEN** `strix_opnsense_last_success_timestamp_seconds` equals T in Unix seconds
