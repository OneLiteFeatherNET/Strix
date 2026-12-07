-- Approximate bot coordinates (openspec add-bot-coordinates, design.md, "Storage").
--
-- lat and lon hold the rounded WGS84 location of a bot (one decimal place). coords_built_at is the
-- build time of the database that produced them: a stored value is replaced only by a newer build, and
-- a bot without an entry is not looked up again for the same build. Nothing is backfilled here; the
-- leader's backfill step fills the rows, in batches.
ALTER TABLE bots
  ADD COLUMN lat             numeric(3,1) NULL,
  ADD COLUMN lon             numeric(4,1) NULL,
  ADD COLUMN coords_built_at timestamptz NULL,
  ADD CONSTRAINT bots_lat_range CHECK (lat BETWEEN -90 AND 90),
  ADD CONSTRAINT bots_lon_range CHECK (lon BETWEEN -180 AND 180);
