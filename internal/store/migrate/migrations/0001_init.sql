-- Initial schema of Strix (openspec design.md, section "Database").

CREATE TABLE bots (
  ip          inet PRIMARY KEY,
  asn         integer,
  as_org      text,
  country     char(2),
  first_seen  timestamptz NOT NULL,
  last_seen   timestamptz NOT NULL,
  sessions    integer NOT NULL,
  max_stage   smallint NOT NULL,             -- 1 ping, 2 login, 3 chat_or_command, 4 payload
  last_brand  text,
  usernames   text[] NOT NULL DEFAULT '{}'   -- 20 most recent distinct; the API shows 5
);

CREATE TABLE sessions (
  session_id       uuid PRIMARY KEY,
  ip               inet NOT NULL REFERENCES bots (ip),
  started_at       timestamptz NOT NULL,
  ended_at         timestamptz,
  duration_ms      integer,                  -- from the disconnect record
  protocol_version text,
  intent           text,
  server_address   text,
  username         text,
  brand            text,
  stage            smallint NOT NULL
);

CREATE TABLE events (
  id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  dedup_key      bytea NOT NULL UNIQUE,
  session_id     uuid NOT NULL REFERENCES sessions (session_id),
  ip             inet NOT NULL,
  ts             timestamptz NOT NULL,
  event          text NOT NULL,              -- handshake, login, client_brand, chat, command, payload, disconnect
  command        text,
  text           text,                       -- at most 256 characters, NUL removed
  payload_kind   text,
  payload_source text
);

CREATE TABLE ingest_cursor (
  name       text PRIMARY KEY,               -- one row, 'loki-lanius'
  position   timestamptz NOT NULL,           -- microsecond precision; the overlap covers rounding
  updated_at timestamptz NOT NULL
);

CREATE TABLE suppressed_ips (
  ip         inet PRIMARY KEY,
  reason     text NOT NULL,                  -- 1 to 200 characters, set by the operator
  created_at timestamptz NOT NULL DEFAULT now()
);

-- The bot indexes end in ip DESC, the tie-breaker of the keyset ORDER BY (design.md deviates from
-- "ip" alone so that the index order matches the query order).
CREATE INDEX bots_last_seen_idx      ON bots (last_seen DESC, ip DESC);
CREATE INDEX bots_first_seen_idx     ON bots (first_seen DESC, ip DESC);
CREATE INDEX bots_sessions_idx       ON bots (sessions DESC, ip DESC);
CREATE INDEX sessions_ip_started_idx ON sessions (ip, started_at DESC);
CREATE INDEX sessions_started_idx    ON sessions (started_at DESC);
CREATE INDEX events_session_ts_idx   ON events (session_id, ts);
CREATE INDEX events_ip_ts_idx        ON events (ip, ts);
CREATE INDEX events_ts_idx           ON events (ts);
