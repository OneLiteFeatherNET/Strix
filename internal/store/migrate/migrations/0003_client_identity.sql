-- Client identity of a login attempt (openspec expose-login-identity, design.md, decision 7). The full
-- UUID is stored per session and is never published; the API shows its first eight characters.
-- Existing sessions stay NULL: nothing is backfilled.

ALTER TABLE sessions
  ADD COLUMN client_uuid      uuid NULL,
  ADD COLUMN client_uuid_kind text NULL
    CHECK (client_uuid_kind IN ('offline', 'other')),
  ADD CONSTRAINT sessions_kind_needs_uuid
    CHECK (client_uuid IS NOT NULL OR client_uuid_kind IS NULL);
