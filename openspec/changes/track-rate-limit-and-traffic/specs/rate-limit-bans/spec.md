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

### Requirement: Only the ingestion leader runs the reconciliation

THE service SHALL poll the firewall and run the ban reconciliation only on the replica that holds the ingestion lock. A replica that does not hold the lock SHALL NOT call the firewall, and a replica that loses the lock SHALL stop.

#### Scenario: A standby replica does not poll

- **GIVEN** another replica holds the ingestion lock
- **WHEN** the poll interval passes
- **THEN** this replica makes no request to the firewall

### Requirement: Each new offense opens a ban with an escalating length

WHEN a successful poll lists an address that has no open offense, THE service SHALL record an offense with the poll time as `detected_at`, its `offense_number`, and a `ban_until` that is the duration of that number in the schedule after `detected_at`.

#### Scenario: Default schedule

- **GIVEN** `STRIX_BAN_SCHEDULE` and `STRIX_BAN_LOOKBACK` are not set
- **WHEN** the schedule is loaded
- **THEN** the durations are 1 hour, 6 hours, 24 hours, 7 days and 30 days, and the lookback is 30 days

#### Scenario: First offense

- **GIVEN** `203.0.113.7` has no offenses
- **WHEN** a successful poll at time T lists it
- **THEN** an offense is recorded with `offense_number` 1 and `ban_until` T plus 1 hour

#### Scenario: Repeat offense inside the window

- **GIVEN** `203.0.113.7` had an offense 10 days ago whose ban has expired
- **WHEN** a successful poll at time T lists it again
- **THEN** a second offense is recorded with `offense_number` 2 and `ban_until` T plus 6 hours

#### Scenario: Offenses beyond the schedule

- **GIVEN** `203.0.113.7` had five offenses within the lookback window
- **WHEN** a successful poll lists it for the sixth time
- **THEN** the sixth offense has `offense_number` 6 and a ban of 30 days

#### Scenario: Clean lookback window starts again at one hour

- **GIVEN** `203.0.113.7`'s last offense was 31 days ago
- **WHEN** a successful poll lists it again
- **THEN** the new offense has `offense_number` 1 and a ban of 1 hour

### Requirement: An address with an open ban is not a new offense

THE service SHALL NOT record a new offense for an address that has an open offense, whether its ban is active or has expired and is awaiting removal.

#### Scenario: Still listed during an active ban

- **GIVEN** `203.0.113.7` has an open offense whose `ban_until` is in the future
- **WHEN** a successful poll lists it
- **THEN** no offense is recorded

### Requirement: Expired bans are removed from the firewall table

WHEN an open offense's `ban_until` has passed, THE service SHALL remove the address from the alias through the OPNsense API and SHALL set `released_at` and `released_by` to `expiry` when the removal succeeds. An address that is no longer listed when its ban expires SHALL get `released_at` without any removal call.

#### Scenario: Expiry removes the entry

- **GIVEN** `203.0.113.7` is listed and its ban expired one minute ago
- **WHEN** the reconciliation runs
- **THEN** the service calls the delete endpoint for `203.0.113.7` once, and the offense gets `released_at` and `released_by` `expiry`

#### Scenario: Entry already gone

- **GIVEN** the ban of `203.0.113.7` expired and the table no longer lists it
- **WHEN** the reconciliation runs
- **THEN** the offense gets `released_at` and no removal call is made

### Requirement: Active bans are re-added when a reload has cleared them

WHEN a successful poll does not list the address of an open offense whose `ban_until` is in the future, THE service SHALL add the address to the alias through the add endpoint. WHEN the add call fails, THE service SHALL keep the offense open, SHALL count the failure in `strix_opnsense_readds_total{result="error"}`, and SHALL keep the address in the gauge `strix_rate_limit_bans_not_enforced` until a call succeeds.

#### Scenario: Filter reload cleared the table

- **GIVEN** an open offense for `203.0.113.7` with `ban_until` one hour ahead, and a table that no longer lists it
- **WHEN** the reconciliation runs
- **THEN** the service sends one add request for `203.0.113.7`, the offense stays open, and `strix_rate_limit_bans_not_enforced` is 0 after the add succeeds

#### Scenario: Add fails after a reload

- **GIVEN** the same state and the firewall API rejects the add
- **WHEN** the reconciliation runs
- **THEN** the offense stays open and `strix_rate_limit_bans_not_enforced` is 1

### Requirement: The database decides, and an API failure keeps the ban

THE service SHALL treat the offense records as the source of truth for expiry. WHEN the removal call fails, THE service SHALL keep the offense open, SHALL leave the address in the table so that it stays blocked, and SHALL log and count the failure.

#### Scenario: API unreachable at expiry

- **GIVEN** the ban of `203.0.113.7` expired and the firewall API is unreachable
- **WHEN** the reconciliation runs
- **THEN** the offense stays open, no `released_at` is set, and `strix_opnsense_removals_total{result="error"}` has increased

#### Scenario: Retry after recovery

- **GIVEN** the removal failed in the previous cycle
- **WHEN** the API is reachable again
- **THEN** the removal is retried in the next cycle and the offense gets `released_at`

### Requirement: A failed poll changes nothing

THE service SHALL NOT record, release or remove any offense when a poll fails. A failure is an HTTP error, a timeout, an unknown alias, an unparsable response or a missing `rows` array.

#### Scenario: Timeout keeps the state

- **GIVEN** three open offenses
- **WHEN** a poll times out
- **THEN** the three offenses are unchanged, no removal call is made, and the failure is logged and counted

#### Scenario: Unauthorized keeps the state

- **GIVEN** three open offenses
- **WHEN** a poll returns HTTP 401
- **THEN** the three offenses are unchanged and no error text contains the API secret

### Requirement: Rollout counts existing entries as first offenses

WHEN the reconciler runs for the first time against a table that already lists addresses, THE service SHALL record each listed address without an open offense as offense 1, detected at that first poll.

#### Scenario: First run with a populated table

- **GIVEN** the table lists `203.0.113.7` and `198.51.100.9` and the database has no offenses
- **WHEN** the first successful poll completes
- **THEN** each address has one offense with `offense_number` 1 and `detected_at` equal to the poll time

### Requirement: Networks in the table are skipped

THE service SHALL skip entries that are not single host addresses, count them in a log line, and not treat them as failures.

#### Scenario: A network entry

- **GIVEN** the table lists `203.0.113.0/24` and `198.51.100.9`
- **WHEN** the poll is processed
- **THEN** only `198.51.100.9` gets an offense

### Requirement: Suppression hides an address and does not change its enforcement

THE service SHALL keep the offense records and the removal behaviour of an address that is in `suppressed_ips`. Suppressed addresses SHALL NOT appear in the public bot views as rate-limited and SHALL NOT be counted in `rateLimitedSources`.

#### Scenario: Suppressed address stays enforced

- **GIVEN** `198.51.100.9` is suppressed and has an open offense
- **WHEN** its ban expires
- **THEN** the service removes it from the table as for any other address

#### Scenario: Suppressed address is hidden

- **GIVEN** `198.51.100.9` is suppressed and has an open offense
- **WHEN** a client requests `/v1/stats`
- **THEN** `rateLimitedSources` does not count it

### Requirement: Manual unban

THE service SHALL provide the command `strix unban <ip>`, which removes the address from the alias through the delete endpoint and sets `released_at` and `released_by` to `manual` on the open offense. The offense history SHALL be kept. WHEN the removal fails, the command SHALL exit with an error and SHALL NOT set `released_at`.

#### Scenario: Unban removes and records

- **GIVEN** `203.0.113.7` has an open offense with an active ban
- **WHEN** the operator runs `strix unban 203.0.113.7`
- **THEN** the address is removed from the table, the offense gets `released_at` and `released_by` `manual`, and the offense row still exists

#### Scenario: Unban fails

- **GIVEN** the firewall API is unreachable
- **WHEN** the operator runs `strix unban 203.0.113.7`
- **THEN** the command exits with an error and the offense is still open

### Requirement: Manual ban

THE service SHALL provide the command `strix ban <ip> --duration <d>`, which adds the address to the alias through the add endpoint and records an offense whose `ban_until` is now plus `<d>`. WHEN the add call fails, THE command SHALL exit with an error and SHALL NOT write a row.

#### Scenario: Manual ban is enforced and recorded

- **GIVEN** the firewall API is reachable
- **WHEN** the operator runs `strix ban 198.51.100.9 --duration 24h`
- **THEN** the address is added to the table and an offense with `ban_until` 24 hours after now is recorded

#### Scenario: Manual ban fails

- **GIVEN** the firewall API is unreachable
- **WHEN** the operator runs the same command
- **THEN** the command exits with an error and no row is written

### Requirement: The API client sends only the list, add and delete calls

THE service SHALL call only `GET /api/firewall/alias_util/list/<alias>`, `POST /api/firewall/alias_util/add/<alias>` and `POST /api/firewall/alias_util/delete/<alias>` for the alias `lanius_abuse`, SHALL send the address of an add or delete call as the form field `address`, and SHALL validate every address as an IP address before sending it. An add or delete result is successful only when the response body has `status` `done`.

#### Scenario: Invalid address

- **GIVEN** an entry that is not an IP address
- **WHEN** the client prepares an add or delete call
- **THEN** no request is sent

#### Scenario: Add or delete reports failed

- **GIVEN** the endpoint returns `status` `failed`
- **WHEN** the reconciler processes the result
- **THEN** the call is counted as an error and the offense stays open

### Requirement: Poll failures are logged and counted, and the API keeps answering

THE service SHALL log each failed poll and removal with the alias name and the failure class, SHALL count them in `strix_opnsense_polls_total` and `strix_opnsense_removals_total`, and SHALL keep serving every API endpoint from the stored state while the firewall is unavailable.

#### Scenario: Firewall down

- **GIVEN** the firewall is unreachable for ten polls
- **WHEN** a client requests `/v1/bots`
- **THEN** the response is 200 with the stored ban state, and `strix_opnsense_polls_total{result="error"}` has increased by ten

### Requirement: Retention of offense records

THE service SHALL delete offense records whose `COALESCE(released_at, ban_until)` is older than 365 days, in the daily retention sweep. Records within the lookback window SHALL NOT be deleted.

#### Scenario: Old offense is removed

- **GIVEN** an offense released 366 days ago and an offense released 30 days ago
- **WHEN** the retention sweep runs
- **THEN** the first is deleted and the second is kept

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

THE service SHALL serve `GET /metrics` on the internal listener only, next to `/healthz` and `/readyz`, and the public route SHALL NOT publish it. The metric series are `strix_opnsense_polls_total{result}`, `strix_opnsense_removals_total{result}`, `strix_opnsense_readds_total{result}`, `strix_opnsense_last_success_timestamp_seconds`, `strix_rate_limited_sources` and `strix_rate_limit_bans_not_enforced`.

#### Scenario: Last success

- **GIVEN** a successful poll at time T
- **WHEN** `/metrics` is read
- **THEN** `strix_opnsense_last_success_timestamp_seconds` equals T in Unix seconds
