-- Rate-limit offenses and traffic bytes (openspec track-rate-limit-and-traffic, design.md, decisions 3
-- and 7). Migration 0003 is taken by the client identity; this change is the next version.
--
-- One row per detection of a source address in the firewall table. At most one offense per address
-- is open (released_at IS NULL). Offenses stay for 365 days after their release, see the retention
-- sweep. Nothing is backfilled: existing sessions and bots keep NULL bytes.
CREATE TABLE rate_limit_offenses (
  id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  ip             inet NOT NULL,
  detected_at    timestamptz NOT NULL,
  offense_number integer NOT NULL CHECK (offense_number >= 1),
  ban_until      timestamptz NOT NULL,
  released_at    timestamptz NULL,
  released_by    text NULL CHECK (released_by IN ('expiry', 'manual')),
  CONSTRAINT rate_limit_offenses_ban_after_detection CHECK (ban_until > detected_at),
  CONSTRAINT rate_limit_offenses_release_after_detection CHECK (released_at IS NULL OR released_at >= detected_at)
);

-- At most one open offense per address.
CREATE UNIQUE INDEX rate_limit_offenses_open_idx ON rate_limit_offenses (ip) WHERE released_at IS NULL;

-- Lookback count and history of one address, newest first.
CREATE INDEX rate_limit_offenses_ip_detected_idx ON rate_limit_offenses (ip, detected_at DESC);

-- Retention sweep: COALESCE(released_at, ban_until) older than the retention window.
CREATE INDEX rate_limit_offenses_end_idx ON rate_limit_offenses (COALESCE(released_at, ban_until));

-- Payload bytes of a session, from the disconnect record of Lanius (provisional names, see
-- ingest/contract.go). NULL until the disconnect record carries a valid value.
ALTER TABLE sessions
  ADD COLUMN bytes_in  bigint NULL,
  ADD COLUMN bytes_out bigint NULL;

-- Sum of the bytes of a bot's retained sessions. NULL while none of its sessions has a value.
ALTER TABLE bots
  ADD COLUMN bytes_in  bigint NULL,
  ADD COLUMN bytes_out bigint NULL;

-- Range sums of the statistics document scan sessions by start time.
CREATE INDEX sessions_started_at_idx ON sessions (started_at);
