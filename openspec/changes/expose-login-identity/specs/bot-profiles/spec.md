## MODIFIED Requirements

### Requirement: Usernames are kept as the twenty most recent distinct names

THE service SHALL keep the 20 most recent distinct usernames of a bot, where the empty string counts as one name. A bot's username list SHALL contain the empty string at most once. The bot list and bot detail SHALL show at most five of them, most recent first. A session without a login name SHALL contribute no name.

#### Scenario: Many usernames

- **GIVEN** a bot used 30 different usernames
- **WHEN** the bot is listed
- **THEN** `usernames` has five entries, the five most recent

#### Scenario: Empty name listed once

- **GIVEN** a bot logged in three times with the empty name and once with `steve`
- **WHEN** the bot is listed
- **THEN** `usernames` contains the empty string once and `steve` once

#### Scenario: Session without a login

- **GIVEN** a bot's only session has no login attempt
- **WHEN** the bot is listed
- **THEN** `usernames` is an empty list

## ADDED Requirements

### Requirement: Client UUIDs are stored per session in full

THE service SHALL store, per session, the client UUID that the client sent and its kind (`offline` or `other`), both NULL when the session carries none. THE service SHALL store the UUID in full, and SHALL NOT store a value that is not a canonical UUID. A session's kind SHALL always be NULL when its UUID is NULL. The full UUID SHALL be kept for the same retention as the session.

#### Scenario: Offline client

- **GIVEN** a login line with a valid UUID and kind `offline`
- **WHEN** the session is stored
- **THEN** the session holds the full UUID and the kind `offline`

#### Scenario: Session without identity

- **GIVEN** a session whose lines carry no `lanius.client_uuid`
- **WHEN** the session is stored
- **THEN** its client UUID and client UUID kind are NULL

#### Scenario: Retention

- **GIVEN** a session with a client UUID that is 366 days old
- **WHEN** the daily retention job runs
- **THEN** the session and its client UUID are deleted
