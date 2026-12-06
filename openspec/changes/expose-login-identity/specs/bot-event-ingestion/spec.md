## ADDED Requirements

### Requirement: The login name is stored as the line sends it

THE ingester SHALL store the login name of a line from `lanius.username` as sent, including the empty string. IF the attribute is absent or is not a JSON string, THEN THE ingester SHALL store no name for that line.

#### Scenario: Login with an empty name

- **GIVEN** a `login` line whose `lanius.username` is the empty string
- **WHEN** the line is stored
- **THEN** the session's username is the empty string
- **AND** the session's username is not NULL

#### Scenario: Line without a name attribute

- **GIVEN** a `handshake` line without `lanius.username`
- **WHEN** the line is stored
- **THEN** the session's username stays NULL

### Requirement: The client identity is stored only when it is valid

THE ingester SHALL store `lanius.client_uuid` only when it is a JSON string in the canonical 8-4-4-4-12 hexadecimal form, in lower case. THE ingester SHALL store `lanius.client_uuid_kind` only when it is exactly `offline` or `other` and the same line carries a valid UUID. A value that does not meet these rules SHALL be dropped, the line SHALL still be stored, and the ingester SHALL count the drop by reason without logging the value.

#### Scenario: Malformed client UUID

- **GIVEN** a `login` line whose `lanius.client_uuid` is `not-a-uuid` and whose `lanius.client_uuid_kind` is `offline`
- **WHEN** the line is stored
- **THEN** the event is stored
- **AND** the session's client UUID and client UUID kind are NULL
- **AND** the cycle log counts one `invalid_client_uuid` and no content of the line is logged

#### Scenario: Unknown kind

- **GIVEN** a `login` line with a valid `lanius.client_uuid` and `lanius.client_uuid_kind` of `mojang`
- **WHEN** the line is stored
- **THEN** the session's client UUID is stored
- **AND** the session's client UUID kind is NULL

#### Scenario: Upper-case UUID

- **GIVEN** a `login` line whose `lanius.client_uuid` is `1A2B3C4D-1111-4222-8333-444455556666`
- **WHEN** the line is stored
- **THEN** the session's client UUID is `1a2b3c4d-1111-4222-8333-444455556666`
