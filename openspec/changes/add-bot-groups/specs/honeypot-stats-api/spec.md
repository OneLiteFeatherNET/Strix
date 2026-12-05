## ADDED Requirements

### Requirement: The group list groups bots by network or by country

THE service SHALL serve `GET /v1/groups` with the required parameter `by`, which SHALL be `asn` or `country`. For `by=asn`, THE service SHALL group the bot rows by `asn`, and for `by=country` by `country`. Bot rows without the grouping value SHALL form one group with `key` `unknown`.

#### Scenario: Groups by network

- **GIVEN** three bots of ASN 64500 and one bot of ASN 64501
- **WHEN** a client requests `/v1/groups?by=asn`
- **THEN** the items contain a group with `key` `64500` and `bots` 3
- **AND** that group has `asn` 64500 and `country` `null`

#### Scenario: Groups by country

- **GIVEN** two bots with country `DE` and one bot with country `US`
- **WHEN** a client requests `/v1/groups?by=country`
- **THEN** the group with `key` `DE` has `country` `DE`, `asn` `null` and `asOrg` `null`
- **AND** its `bots` is 2

### Requirement: Each group item states its key and its network fields

THE service SHALL give each group item a `key`: the decimal ASN as a string for `by=asn`, the ISO alpha-2 code in upper case for `by=country`, and `unknown` for bots without the grouping value. For `by=asn`, `asn` SHALL be the integer, `asOrg` the `as_org` of the bot in the group with the most recent `last_seen` that has one (or `null`), and `country` `null`. For `by=country`, `country` SHALL be the code, and `asn` and `asOrg` `null`. For `unknown`, `asn` and `country` SHALL be `null`.

#### Scenario: Unknown bucket

- **GIVEN** two bots without an ASN and one bot of ASN 64500
- **WHEN** a client requests `/v1/groups?by=asn`
- **THEN** a group with `key` `unknown` has `bots` 2, `asn` `null` and `asOrg` `null`

#### Scenario: ASOrg follows the most recent bot

- **GIVEN** bot A of ASN 64500 with `as_org` `Old Name`, last seen on day 1
- **AND** bot B of ASN 64500 with `as_org` `New Name`, last seen on day 4
- **WHEN** a client requests `/v1/groups?by=asn`
- **THEN** the group 64500 has `asOrg` `New Name`

### Requirement: Group figures are computed over the bots of each group

THE service SHALL report in each group item `bots` (the number of bot rows in the group), `sessions` (the sum of their sessions), `firstSeen` (the minimum `first_seen`), `lastSeen` (the maximum `last_seen`) and `maxStage` (the furthest stage of any bot in the group, one of `ping`, `login`, `chat_or_command`, `payload`). THE response SHALL be a JSON object with `generatedAt` (the computation time in UTC, RFC 3339), `by` (the request value) and `items`.

#### Scenario: Group figures

- **GIVEN** bot A in group 64500 with 2 sessions, first seen on day 1 and last seen on day 3, maximum stage `login`
- **AND** bot B in group 64500 with 5 sessions, first seen on day 2 and last seen on day 5, maximum stage `payload`
- **WHEN** a client requests `/v1/groups?by=asn`
- **THEN** the group 64500 has `bots` 2, `sessions` 7, `firstSeen` day 1, `lastSeen` day 5 and `maxStage` `payload`

#### Scenario: Response envelope

- **WHEN** a client requests `/v1/groups?by=country`
- **THEN** the response has `generatedAt`, `by` `country` and an `items` array
- **AND** the response has no `nextCursor`

### Requirement: The group list sorts descending with a fixed tie-break and a bounded size

THE service SHALL accept `sort` with the values `bots`, `sessions` and `last_seen`, defaulting to `bots`. All sorts SHALL be descending on the value named by `sort`. Groups with equal sort values SHALL be ordered by `key` ascending, compared as text in byte order. THE service SHALL accept `limit` as an integer from 1 to 100, defaulting to 50, and SHALL return at most `limit` items. The response SHALL contain no cursor.

#### Scenario: Default sort

- **WHEN** a client requests `/v1/groups?by=country`
- **THEN** the items are ordered by `bots`, largest first

#### Scenario: Tie on the sort value

- **GIVEN** the groups `US` and `DE` both have `bots` 4
- **WHEN** a client requests `/v1/groups?by=country`
- **THEN** `DE` appears before `US`

#### Scenario: Limit applies to the list

- **GIVEN** 30 countries have bots
- **WHEN** a client requests `/v1/groups?by=country&limit=5`
- **THEN** the response has 5 items

#### Scenario: Unknown sort value

- **WHEN** a client requests `/v1/groups?by=asn&sort=name`
- **THEN** the response status is 400
- **AND** the body is a JSON object with an error message

#### Scenario: Missing grouping value

- **WHEN** a client requests `/v1/groups`
- **THEN** the response status is 400
- **AND** the body is a JSON object with an error message

#### Scenario: Unknown grouping value

- **WHEN** a client requests `/v1/groups?by=org`
- **THEN** the response status is 400

#### Scenario: Limit out of range

- **WHEN** a client requests `/v1/groups?by=asn&limit=0`
- **THEN** the response status is 400

#### Scenario: Repeated parameter

- **WHEN** a client requests `/v1/groups?by=asn&by=country`
- **THEN** the response status is 400

### Requirement: The group response carries no address, name or bot text

NO response of `GET /v1/groups` SHALL contain a source address, a username, a brand, a command, a chat text, a server address or a password. Suppressed addresses (bot-profiles capability) SHALL NOT be counted in any group, in `bots`, `sessions`, `firstSeen`, `lastSeen`, `maxStage` or `asOrg`.

#### Scenario: Suppressed bot is not counted

- **GIVEN** bot `203.0.113.7` of ASN 64500 with 10 sessions was suppressed
- **AND** no other bot of ASN 64500 remains
- **WHEN** a client requests `/v1/groups?by=asn` after the bot-view cache has expired
- **THEN** the group `64500` is absent from the items

#### Scenario: Addresses are not in the response

- **GIVEN** the store holds bots with addresses and usernames
- **WHEN** a client requests `/v1/groups?by=asn`
- **THEN** neither an address nor a username appears anywhere in the response

## MODIFIED Requirements

### Requirement: The bot list filters by sort, stage, country and text

THE service SHALL accept `sort` with the values `last_seen`, `first_seen` and `sessions`; `stage` with the values `ping`, `login`, `chat_or_command` and `payload`; `country` as a two-letter ISO code in either case; `asn` as a positive decimal integer; and `q` of 1 to 64 characters. WHEN several filters are given, THE service SHALL return only the bots that match all of them. `q` SHALL match the start of the address or a case-insensitive part of the organisation name, and `LIKE` metacharacters in `q` SHALL match literally. A bot without an ASN SHALL NOT match any `asn` value.

#### Scenario: Country filter

- **WHEN** a client requests `/v1/bots?country=de`
- **THEN** every item has `country` `DE`

#### Scenario: Stage filter

- **WHEN** a client requests `/v1/bots?stage=payload`
- **THEN** every item has `maxStage` `payload`

#### Scenario: Network filter

- **WHEN** a client requests `/v1/bots?asn=64500`
- **THEN** every item has `asn` 64500

#### Scenario: Network filter combined with stage

- **WHEN** a client requests `/v1/bots?asn=64500&stage=payload`
- **THEN** every item has `asn` 64500 and `maxStage` `payload`

#### Scenario: Invalid country

- **WHEN** a client requests `/v1/bots?country=Germany`
- **THEN** the response status is 400

#### Scenario: Invalid network

- **WHEN** a client requests `/v1/bots?asn=0`
- **THEN** the response status is 400

#### Scenario: Repeated parameter

- **WHEN** a client requests `/v1/bots?stage=login&stage=payload`
- **THEN** the response status is 400

### Requirement: Responses are cacheable by browsers and limited to the website origins

THE service SHALL send `Cache-Control: public, max-age=300` on successful statistics responses and `Cache-Control: public, max-age=60` on successful bot list, bot detail, activity and group responses. THE service SHALL allow cross-origin requests only from the origins on its configured allowlist, and SHALL NOT send an allow-origin header for any other origin.

#### Scenario: Request from the website

- **WHEN** the website origin on the allowlist requests `/v1/groups?by=asn`
- **THEN** the response carries an allow-origin header for that origin
- **AND** the response carries `Cache-Control: public, max-age=60`

#### Scenario: Request from another origin

- **WHEN** an origin that is not on the allowlist requests `/v1/groups?by=asn`
- **THEN** the response carries no allow-origin header

#### Scenario: Error responses are not cached

- **WHEN** a request to `/v1/groups` fails with 400 or 404
- **THEN** the response carries `Cache-Control: no-store`
