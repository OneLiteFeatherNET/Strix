package postgres

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/jackc/pgx/v5"
)

// Statements of the ingestion write. Each takes its values as parallel arrays, one element per row.
const (
	// lockSuppressedSQL makes a batch wait for a suppression that is being committed, and makes the
	// suppression wait for a batch that is being written.
	lockSuppressedSQL = "LOCK TABLE suppressed_ips IN SHARE MODE"

	suppressedAmongSQL = "SELECT ip FROM suppressed_ips WHERE ip = ANY($1::inet[])"

	// upsertBotShellsSQL creates the bot rows of the batch before their sessions reference them, and
	// merges the geo data. The derived fields of a new row are placeholders until recomputeBotsSQL runs
	// in the same transaction.
	// The coordinates follow the rule of the backfill (coordsSetSQL): they are set when the bot has none
	// or its build is older than the build of the batch, and kept otherwise.
	upsertBotShellsSQL = `
INSERT INTO bots (ip, asn, as_org, country, first_seen, last_seen, sessions, max_stage, lat, lon, coords_built_at)
SELECT g.ip, g.asn, g.as_org, g.country, now(), now(), 0, 0, g.lat::numeric(3,1), g.lon::numeric(4,1), g.built
FROM unnest($1::inet[], $2::integer[], $3::text[], $4::text[], $5::float8[], $6::float8[], $7::timestamptz[])
  AS g (ip, asn, as_org, country, lat, lon, built)
ON CONFLICT (ip) DO UPDATE SET
  asn     = COALESCE(EXCLUDED.asn, bots.asn),
  as_org  = COALESCE(EXCLUDED.as_org, bots.as_org),
  country = COALESCE(EXCLUDED.country, bots.country),
  lat             = CASE WHEN bots.coords_built_at IS NULL OR bots.coords_built_at < EXCLUDED.coords_built_at
                         THEN EXCLUDED.lat ELSE bots.lat END,
  lon             = CASE WHEN bots.coords_built_at IS NULL OR bots.coords_built_at < EXCLUDED.coords_built_at
                         THEN EXCLUDED.lon ELSE bots.lon END,
  coords_built_at = CASE WHEN bots.coords_built_at IS NULL OR bots.coords_built_at < EXCLUDED.coords_built_at
                         THEN EXCLUDED.coords_built_at ELSE bots.coords_built_at END`

	// The client identity is written as a pair: a session update with a UUID replaces the kind too, and
	// an update without one keeps both. The kind is NULL whenever the UUID is NULL (the migration checks it).
	upsertSessionsSQL = `
INSERT INTO sessions (session_id, ip, started_at, ended_at, duration_ms, protocol_version, intent,
                      server_address, username, brand, stage, client_uuid, client_uuid_kind, bytes_in, bytes_out)
SELECT x.session_id, x.ip, x.started_at, x.ended_at, x.duration_ms, x.protocol_version, x.intent,
       x.server_address, x.username, x.brand, x.stage, x.client_uuid, x.client_uuid_kind, x.bytes_in, x.bytes_out
FROM unnest($1::uuid[], $2::inet[], $3::timestamptz[], $4::timestamptz[], $5::integer[], $6::text[],
            $7::text[], $8::text[], $9::text[], $10::text[], $11::smallint[], $12::uuid[], $13::text[],
            $14::bigint[], $15::bigint[])
  AS x (session_id, ip, started_at, ended_at, duration_ms, protocol_version, intent,
        server_address, username, brand, stage, client_uuid, client_uuid_kind, bytes_in, bytes_out)
ON CONFLICT (session_id) DO UPDATE SET
  started_at       = LEAST(sessions.started_at, EXCLUDED.started_at),
  ended_at         = COALESCE(EXCLUDED.ended_at, sessions.ended_at),
  duration_ms      = COALESCE(EXCLUDED.duration_ms, sessions.duration_ms),
  protocol_version = COALESCE(EXCLUDED.protocol_version, sessions.protocol_version),
  intent           = COALESCE(EXCLUDED.intent, sessions.intent),
  server_address   = COALESCE(EXCLUDED.server_address, sessions.server_address),
  username         = COALESCE(EXCLUDED.username, sessions.username),
  brand            = COALESCE(EXCLUDED.brand, sessions.brand),
  client_uuid      = COALESCE(EXCLUDED.client_uuid, sessions.client_uuid),
  client_uuid_kind = CASE WHEN EXCLUDED.client_uuid IS NOT NULL
                          THEN EXCLUDED.client_uuid_kind ELSE sessions.client_uuid_kind END,
  bytes_in         = COALESCE(EXCLUDED.bytes_in, sessions.bytes_in),
  bytes_out        = COALESCE(EXCLUDED.bytes_out, sessions.bytes_out),
  stage            = GREATEST(sessions.stage, EXCLUDED.stage)
WHERE EXCLUDED.started_at < sessions.started_at
   OR (EXCLUDED.bytes_in IS NOT NULL AND EXCLUDED.bytes_in IS DISTINCT FROM sessions.bytes_in)
   OR (EXCLUDED.bytes_out IS NOT NULL AND EXCLUDED.bytes_out IS DISTINCT FROM sessions.bytes_out)
   OR (EXCLUDED.ended_at IS NOT NULL AND EXCLUDED.ended_at IS DISTINCT FROM sessions.ended_at)
   OR (EXCLUDED.duration_ms IS NOT NULL AND EXCLUDED.duration_ms IS DISTINCT FROM sessions.duration_ms)
   OR (EXCLUDED.protocol_version IS NOT NULL AND EXCLUDED.protocol_version IS DISTINCT FROM sessions.protocol_version)
   OR (EXCLUDED.intent IS NOT NULL AND EXCLUDED.intent IS DISTINCT FROM sessions.intent)
   OR (EXCLUDED.server_address IS NOT NULL AND EXCLUDED.server_address IS DISTINCT FROM sessions.server_address)
   OR (EXCLUDED.username IS NOT NULL AND EXCLUDED.username IS DISTINCT FROM sessions.username)
   OR (EXCLUDED.brand IS NOT NULL AND EXCLUDED.brand IS DISTINCT FROM sessions.brand)
   OR (EXCLUDED.client_uuid IS NOT NULL AND EXCLUDED.client_uuid IS DISTINCT FROM sessions.client_uuid)
   OR (EXCLUDED.client_uuid_kind IS NOT NULL AND EXCLUDED.client_uuid_kind IS DISTINCT FROM sessions.client_uuid_kind)
   OR EXCLUDED.stage > sessions.stage
RETURNING ip`

	insertEventsSQL = `
INSERT INTO events (dedup_key, session_id, ip, ts, event, command, text, payload_kind, payload_source)
SELECT x.dedup_key, x.session_id, x.ip, x.ts, x.event, x.command, x.text, x.payload_kind, x.payload_source
FROM unnest($1::bytea[], $2::uuid[], $3::inet[], $4::timestamptz[], $5::text[], $6::text[], $7::text[],
            $8::text[], $9::text[])
  AS x (dedup_key, session_id, ip, ts, event, command, text, payload_kind, payload_source)
ON CONFLICT (dedup_key) DO NOTHING
RETURNING ip`

	// notifyBotsSQL sends one notification per distinct address of the batch on the bots channel. The
	// notifications are delivered only when the transaction commits.
	notifyBotsSQL = "SELECT pg_notify('" + BotsChannel + "', host(t.ip)) FROM unnest($1::inet[]) AS t (ip)"

	upsertCursorSQL = `
INSERT INTO ingest_cursor (name, position, updated_at) VALUES ($1, $2, now())
ON CONFLICT (name) DO UPDATE SET
  position   = GREATEST(ingest_cursor.position, EXCLUDED.position),
  updated_at = now()`
)

// WriteBatch stores sessions, events, derived bot rows and the cursor in one transaction. Addresses
// that are suppressed are skipped; the batch is rolled back as a whole when any statement fails.
func (s *Store) WriteBatch(ctx context.Context, b store.Batch) (store.WriteResult, error) {
	for _, e := range b.Events {
		if len(e.DedupKey) == 0 {
			return store.WriteResult{}, errors.New("store: event without dedup key")
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return store.WriteResult{}, fmt.Errorf("store: begin batch: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, lockSuppressedSQL); err != nil {
		return store.WriteResult{}, fmt.Errorf("store: lock suppressed_ips: %w", err)
	}
	suppressed, err := suppressedAmong(ctx, tx, batchAddresses(b))
	if err != nil {
		return store.WriteResult{}, err
	}

	var res store.WriteResult
	events := make([]store.Event, 0, len(b.Events))
	for _, e := range b.Events {
		if suppressed[e.IP] {
			res.SkippedSuppressed++
			continue
		}
		events = append(events, e)
	}
	updates := make([]store.SessionUpdate, 0, len(b.Sessions))
	for _, u := range b.Sessions {
		if !suppressed[u.IP] {
			updates = append(updates, u)
		}
	}
	events = dedupeEvents(events)
	sessions := mergeSessions(updates)

	if touched := touchedAddresses(events, sessions); len(touched) > 0 {
		lats, lons, built := coordsColumns(touched, b.Geo)
		if _, err := tx.Exec(ctx, upsertBotShellsSQL, touched, geoColumn(touched, b.Geo, geoASN),
			geoColumn(touched, b.Geo, geoASOrg), geoColumn(touched, b.Geo, geoCountry),
			lats, lons, built); err != nil {
			return store.WriteResult{}, fmt.Errorf("store: upsert bots: %w", err)
		}
		changedSessions, err := upsertSessions(ctx, tx, sessions)
		if err != nil {
			return store.WriteResult{}, err
		}
		insertedEvents, err := insertEvents(ctx, tx, events)
		if err != nil {
			return store.WriteResult{}, err
		}
		res.Inserted = len(insertedEvents)
		if err := recomputeBots(ctx, tx, touched); err != nil {
			return store.WriteResult{}, err
		}
		// Only bots that gained an event or a new or updated session are announced. A replayed batch
		// changes nothing and sends no notification.
		if changed := sortedUnique(append(insertedEvents, changedSessions...)); len(changed) > 0 {
			if _, err := tx.Exec(ctx, notifyBotsSQL, changed); err != nil {
				return store.WriteResult{}, fmt.Errorf("store: notify changed bots: %w", err)
			}
		}
	}

	if !b.Cursor.IsZero() {
		if _, err := tx.Exec(ctx, upsertCursorSQL, store.CursorName, b.Cursor.UTC()); err != nil {
			return store.WriteResult{}, fmt.Errorf("store: advance cursor: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return store.WriteResult{}, fmt.Errorf("store: commit batch: %w", err)
	}
	return res, nil
}

// batchAddresses returns every address that the batch mentions, before suppression is applied.
func batchAddresses(b store.Batch) []netip.Addr {
	addrs := make([]netip.Addr, 0, len(b.Events)+len(b.Sessions))
	for _, e := range b.Events {
		addrs = append(addrs, e.IP)
	}
	for _, u := range b.Sessions {
		addrs = append(addrs, u.IP)
	}
	return sortedUnique(addrs)
}

// touchedAddresses returns the distinct addresses of the events and sessions that will be written.
func touchedAddresses(events []store.Event, sessions []store.SessionUpdate) []netip.Addr {
	addrs := make([]netip.Addr, 0, len(events)+len(sessions))
	for _, e := range events {
		addrs = append(addrs, e.IP)
	}
	for _, u := range sessions {
		addrs = append(addrs, u.IP)
	}
	return sortedUnique(addrs)
}

// suppressedAmong returns the addresses among addrs that are in suppressed_ips.
func suppressedAmong(ctx context.Context, q querier, addrs []netip.Addr) (map[netip.Addr]bool, error) {
	out := make(map[netip.Addr]bool)
	if len(addrs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, suppressedAmongSQL, addrs)
	if err != nil {
		return nil, fmt.Errorf("store: read suppressed addresses: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ip netip.Addr
		if err := rows.Scan(&ip); err != nil {
			return nil, fmt.Errorf("store: scan suppressed address: %w", err)
		}
		out[ip] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read suppressed addresses: %w", err)
	}
	return out, nil
}

// geoField selects one field of store.Geo.
type geoField int

const (
	geoASN geoField = iota
	geoASOrg
	geoCountry
)

// geoColumn returns one geo field per address, nil where the batch has no value for it.
func geoColumn(ips []netip.Addr, geo map[netip.Addr]store.Geo, field geoField) any {
	switch field {
	case geoASN:
		out := make([]*int32, len(ips))
		for i, ip := range ips {
			out[i] = geo[ip].ASN
		}
		return out
	case geoASOrg:
		out := make([]*string, len(ips))
		for i, ip := range ips {
			out[i] = geo[ip].ASOrg
		}
		return out
	default:
		out := make([]*string, len(ips))
		for i, ip := range ips {
			out[i] = geo[ip].Country
		}
		return out
	}
}

// upsertSessions writes the merged session updates and returns the addresses of the sessions that were
// inserted or changed. Each session appears once, as the statement requires.
func upsertSessions(ctx context.Context, q querier, sessions []store.SessionUpdate) ([]netip.Addr, error) {
	if len(sessions) == 0 {
		return nil, nil
	}
	n := len(sessions)
	ids := make([]string, n)
	ips := make([]netip.Addr, n)
	started := make([]time.Time, n)
	ended := make([]*time.Time, n)
	durations := make([]*int32, n)
	protocols := make([]*string, n)
	intents := make([]*string, n)
	servers := make([]*string, n)
	usernames := make([]*string, n)
	brands := make([]*string, n)
	stages := make([]int16, n)
	clientUUIDs := make([]*string, n)
	clientUUIDKinds := make([]*string, n)
	bytesIn := make([]*int64, n)
	bytesOut := make([]*int64, n)
	for i, u := range sessions {
		bytesIn[i] = u.BytesIn
		bytesOut[i] = u.BytesOut
		ids[i] = u.SessionID
		ips[i] = u.IP
		started[i] = u.StartedAt.UTC()
		if u.EndedAt != nil {
			t := u.EndedAt.UTC()
			ended[i] = &t
		}
		durations[i] = u.DurationMs
		protocols[i] = u.ProtocolVersion
		intents[i] = u.Intent
		servers[i] = u.ServerAddress
		usernames[i] = u.Username
		brands[i] = u.Brand
		stages[i] = int16(u.Stage)
		clientUUIDs[i] = u.ClientUUID
		clientUUIDKinds[i] = u.ClientUUIDKind
	}
	rows, err := q.Query(ctx, upsertSessionsSQL, ids, ips, started, ended, durations, protocols,
		intents, servers, usernames, brands, stages, clientUUIDs, clientUUIDKinds, bytesIn, bytesOut)
	if err != nil {
		return nil, fmt.Errorf("store: upsert sessions: %w", err)
	}
	changed, err := scanAddrs(rows)
	if err != nil {
		return nil, fmt.Errorf("store: upsert sessions: %w", err)
	}
	return changed, nil
}

// insertEvents writes the deduplicated events and returns the address of each event that was new.
// Duplicates that the statement skipped are not returned.
func insertEvents(ctx context.Context, q querier, events []store.Event) ([]netip.Addr, error) {
	if len(events) == 0 {
		return nil, nil
	}
	n := len(events)
	keys := make([][]byte, n)
	ids := make([]string, n)
	ips := make([]netip.Addr, n)
	times := make([]time.Time, n)
	kinds := make([]string, n)
	commands := make([]*string, n)
	texts := make([]*string, n)
	payloadKinds := make([]*string, n)
	payloadSources := make([]*string, n)
	for i, e := range events {
		keys[i] = e.DedupKey
		ids[i] = e.SessionID
		ips[i] = e.IP
		times[i] = e.Time.UTC()
		kinds[i] = e.Kind
		commands[i] = e.Command
		texts[i] = e.Text
		payloadKinds[i] = e.PayloadKind
		payloadSources[i] = e.PayloadSource
	}
	rows, err := q.Query(ctx, insertEventsSQL, keys, ids, ips, times, kinds, commands, texts,
		payloadKinds, payloadSources)
	if err != nil {
		return nil, fmt.Errorf("store: insert events: %w", err)
	}
	inserted, err := scanAddrs(rows)
	if err != nil {
		return nil, fmt.Errorf("store: insert events: %w", err)
	}
	return inserted, nil
}

// scanAddrs reads the address of every row and closes rows.
func scanAddrs(rows pgx.Rows) ([]netip.Addr, error) {
	defer rows.Close()
	var out []netip.Addr
	for rows.Next() {
		var ip netip.Addr
		if err := rows.Scan(&ip); err != nil {
			return nil, err
		}
		out = append(out, ip)
	}
	return out, rows.Err()
}
