package postgres

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/jackc/pgx/v5"
)

// Cursor returns the stored ingestion position. ok is false before the first batch.
func (s *Store) Cursor(ctx context.Context) (time.Time, bool, error) {
	var position time.Time
	err := s.pool.QueryRow(ctx, "SELECT position FROM ingest_cursor WHERE name = $1", store.CursorName).Scan(&position)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store: read cursor: %w", err)
	}
	return position.UTC(), true, nil
}

// SessionAddresses returns the address of each stored session among sessionIDs, in one query. An ID
// that is not stored is absent from the result. Empty input returns an empty map without a query.
func (s *Store) SessionAddresses(ctx context.Context, sessionIDs []string) (map[string]netip.Addr, error) {
	out := make(map[string]netip.Addr, len(sessionIDs))
	if len(sessionIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, "SELECT session_id, ip FROM sessions WHERE session_id = ANY($1::uuid[])", sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("store: read session addresses: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ip netip.Addr
		if err := rows.Scan(&id, &ip); err != nil {
			return nil, fmt.Errorf("store: scan session address: %w", err)
		}
		out[id] = ip
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read session addresses: %w", err)
	}
	return out, nil
}

// ListBots returns up to f.Limit bots in the order of f.Sort, after the keyset of f.After. Ties of the
// sort column are broken by address, descending. Suppressed addresses are never returned.
func (s *Store) ListBots(ctx context.Context, f store.BotFilter) ([]store.BotRow, error) {
	column, err := botOrderColumn(f.Sort)
	if err != nil {
		return nil, err
	}
	if f.Limit < 0 {
		return nil, errNegativeLimit
	}

	var args []any
	placeholder := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	conds := []string{notSuppressed}
	if f.After != nil {
		if column == "sessions" {
			conds = append(conds, fmt.Sprintf("(b.sessions, b.ip) < (%s, %s)", placeholder(f.After.Count), placeholder(f.After.IP)))
		} else {
			conds = append(conds, fmt.Sprintf("(b.%s, b.ip) < (%s, %s)", column, placeholder(f.After.Time.UTC()), placeholder(f.After.IP)))
		}
	}
	if f.Stage != store.StageNone {
		conds = append(conds, "b.max_stage = "+placeholder(int16(f.Stage)))
	}
	if f.Country != "" {
		conds = append(conds, "b.country = "+placeholder(f.Country))
	}
	if f.Query != "" {
		escaped := escapeLike(f.Query)
		conds = append(conds, fmt.Sprintf("(b.ip::text LIKE %s ESCAPE '\\' OR b.as_org ILIKE %s ESCAPE '\\')",
			placeholder(escaped+"%"), placeholder("%"+escaped+"%")))
	}
	if f.ASN != 0 {
		conds = append(conds, "b.asn = "+placeholder(f.ASN))
	}
	// Each session filter is its own EXISTS: the filters are evaluated over the sessions of the bot
	// independently, as the honeypot-stats-api spec requires.
	if f.RateLimited {
		conds = append(conds, "EXISTS (SELECT 1 FROM rate_limit_offenses o WHERE o.ip = b.ip AND o.released_at IS NULL AND o.ban_until > "+placeholder(f.Window.Now.UTC())+")")
	}
	if f.Protocol != "" {
		conds = append(conds, "EXISTS (SELECT 1 FROM sessions s WHERE s.ip = b.ip AND s.protocol_version = "+placeholder(f.Protocol)+")")
	}
	if f.Brand != "" {
		conds = append(conds, "EXISTS (SELECT 1 FROM sessions s WHERE s.ip = b.ip AND lower(s.brand) = "+placeholder(f.Brand)+")")
	}
	if f.Username != "" {
		conds = append(conds, "EXISTS (SELECT 1 FROM sessions s WHERE s.ip = b.ip AND lower(s.username) = "+placeholder(f.Username)+")")
	}
	if f.Server != "" {
		conds = append(conds, "EXISTS (SELECT 1 FROM sessions s WHERE s.ip = b.ip AND lower(s.server_address) = "+placeholder(f.Server)+")")
	}
	query := fmt.Sprintf("SELECT %s FROM bots b WHERE %s ORDER BY b.%s DESC, b.ip DESC LIMIT %s",
		botColumns, strings.Join(conds, " AND "), column, placeholder(f.Limit))

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list bots: %w", err)
	}
	defer rows.Close()
	var out []store.BotRow
	for rows.Next() {
		row, err := scanBot(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan bot: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list bots: %w", err)
	}
	if err := decorateBots(ctx, s.pool, out, f.Window); err != nil {
		return nil, err
	}
	return out, nil
}

// BotsByAddress returns the public bots among ips in one query, in no particular order. Suppressed
// addresses and addresses without a bot row are absent. Each row carries the client identity of the
// bot's most recent session with a UUID, from a lateral join of the same query.
func (s *Store) BotsByAddress(ctx context.Context, ips []netip.Addr, w store.OffenseWindow) ([]store.BotRow, error) {
	if len(ips) == 0 {
		return nil, nil
	}
	query := `
SELECT ` + botColumns + `, id.prefix, id.kind
FROM bots b
LEFT JOIN LATERAL (
  SELECT ` + clientUUIDPrefixSQL + ` AS prefix, s.client_uuid_kind AS kind
  FROM sessions s
  WHERE s.ip = b.ip AND s.client_uuid IS NOT NULL
  ORDER BY s.started_at DESC, s.session_id DESC
  LIMIT 1
) id ON true
WHERE b.ip = ANY($1::inet[]) AND ` + notSuppressed
	rows, err := s.pool.Query(ctx, query, ips)
	if err != nil {
		return nil, fmt.Errorf("store: bots by address: %w", err)
	}
	defer rows.Close()
	var out []store.BotRow
	for rows.Next() {
		var prefix, kind *string
		row, err := scanBot(rows, &prefix, &kind)
		if err != nil {
			return nil, fmt.Errorf("store: scan bot: %w", err)
		}
		row.ClientUUIDPrefix, row.ClientUUIDKind = prefix, kind
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: bots by address: %w", err)
	}
	if err := decorateBots(ctx, s.pool, out, w); err != nil {
		return nil, err
	}
	return out, nil
}

// BotDetail returns one bot with up to sessionLimit sessions, newest first, and up to eventLimit
// events of each session in time order. ok is false when the address is unknown or suppressed.
func (s *Store) BotDetail(ctx context.Context, ip netip.Addr, sessionLimit, eventLimit int, w store.OffenseWindow) (store.BotDetail, bool, error) {
	if !ip.IsValid() {
		return store.BotDetail{}, false, errors.New("store: bot detail needs a valid address")
	}
	if sessionLimit < 0 || eventLimit < 0 {
		return store.BotDetail{}, false, errNegativeLimit
	}

	// One repeatable-read snapshot, so the bot row and its sessions agree.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return store.BotDetail{}, false, fmt.Errorf("store: begin bot detail: %w", err)
	}
	defer tx.Rollback(ctx)

	bot, err := scanBot(tx.QueryRow(ctx,
		"SELECT "+botColumns+" FROM bots b WHERE b.ip = $1 AND "+notSuppressed, ip))
	if errors.Is(err, pgx.ErrNoRows) {
		return store.BotDetail{}, false, nil
	}
	if err != nil {
		return store.BotDetail{}, false, fmt.Errorf("store: read bot: %w", err)
	}
	bots := []store.BotRow{bot}
	if err := decorateBots(ctx, tx, bots, w); err != nil {
		return store.BotDetail{}, false, err
	}
	bot = bots[0]

	sessions, err := botSessions(ctx, tx, ip, sessionLimit, eventLimit)
	if err != nil {
		return store.BotDetail{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return store.BotDetail{}, false, fmt.Errorf("store: end bot detail: %w", err)
	}
	return store.BotDetail{Bot: bot, Sessions: sessions}, true, nil
}

// botSessions reads the newest sessions of ip with their first events. A LATERAL subquery limits the
// events of each session; a LEFT join keeps sessions that have no events.
func botSessions(ctx context.Context, q querier, ip netip.Addr, sessionLimit, eventLimit int) ([]store.SessionView, error) {
	const query = `
SELECT ` + sessionColumns + `,
       ev.ts, ev.event, ev.command, ev.text, ev.payload_kind, ev.payload_source
FROM (
  SELECT s.* FROM sessions s
  WHERE s.ip = $1
  ORDER BY s.started_at DESC, s.session_id DESC
  LIMIT $2
) s
LEFT JOIN LATERAL (
  SELECT e.id, e.ts, e.event, e.command, e.text, e.payload_kind, e.payload_source
  FROM events e
  WHERE e.session_id = s.session_id
  ORDER BY e.ts, e.id
  LIMIT $3
) ev ON true
ORDER BY s.started_at DESC, s.session_id DESC, ev.ts, ev.id`

	rows, err := q.Query(ctx, query, ip, sessionLimit, eventLimit)
	if err != nil {
		return nil, fmt.Errorf("store: read sessions: %w", err)
	}
	defer rows.Close()

	sessions := []store.SessionView{}
	lastID := ""
	for rows.Next() {
		var (
			evTime    *time.Time
			evKind    *string
			evCommand *string
			evText    *string
			evPKind   *string
			evPSource *string
		)
		id, sv, err := scanSessionWithEvent(rows, &evTime, &evKind, &evCommand, &evText, &evPKind, &evPSource)
		if err != nil {
			return nil, fmt.Errorf("store: scan session: %w", err)
		}
		if id != lastID {
			sv.Events = []store.EventView{}
			sessions = append(sessions, sv)
			lastID = id
		}
		if evTime != nil {
			i := len(sessions) - 1
			sessions[i].Events = append(sessions[i].Events, store.EventView{
				Time:          evTime.UTC(),
				Kind:          derefString(evKind),
				Command:       evCommand,
				Text:          evText,
				PayloadKind:   evPKind,
				PayloadSource: evPSource,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read sessions: %w", err)
	}
	return sessions, nil
}

// scanSessionWithEvent reads a session row followed by the event columns of botSessions.
func scanSessionWithEvent(r scanner, evTime **time.Time, evKind, evCommand, evText, evPKind, evPSource **string) (string, store.SessionView, error) {
	var (
		id    string
		v     store.SessionView
		stage int16
	)
	err := r.Scan(&id, &v.StartedAt, &v.EndedAt, &v.DurationMs, &v.ProtocolVersion, &v.Intent,
		&v.ServerAddress, &v.Username, &v.Brand, &stage, &v.ClientUUIDPrefix, &v.ClientUUIDKind,
		&v.BytesIn, &v.BytesOut, evTime, evKind, evCommand, evText, evPKind, evPSource)
	if err != nil {
		return "", store.SessionView{}, err
	}
	v.SessionID = id
	v.StartedAt = v.StartedAt.UTC()
	if v.EndedAt != nil {
		ended := v.EndedAt.UTC()
		v.EndedAt = &ended
	}
	v.Stage = store.Stage(stage)
	return id, v, nil
}

// derefString returns the value of p, or "" when p is nil.
func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Activity returns the newest sessions across all bots, newest first, up to limit rows. Suppressed
// addresses are not listed.
func (s *Store) Activity(ctx context.Context, limit int) ([]store.ActivityRow, error) {
	if limit < 0 {
		return nil, errNegativeLimit
	}
	const query = `
SELECT b.ip, b.country, b.asn, b.as_org, b.lat::float8, b.lon::float8, ` + sessionColumns + `
FROM sessions s
JOIN bots b ON b.ip = s.ip
WHERE NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = s.ip)
ORDER BY s.started_at DESC, s.session_id DESC
LIMIT $1`

	rows, err := s.pool.Query(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("store: activity: %w", err)
	}
	defer rows.Close()
	var out []store.ActivityRow
	for rows.Next() {
		var (
			row      store.ActivityRow
			ip       netip.Addr
			stage    int16
			id       string
			sv       store.SessionView
			lat, lon *float64
		)
		err := rows.Scan(&ip, &row.Country, &row.ASN, &row.ASOrg, &lat, &lon,
			&id, &sv.StartedAt, &sv.EndedAt, &sv.DurationMs, &sv.ProtocolVersion, &sv.Intent,
			&sv.ServerAddress, &sv.Username, &sv.Brand, &stage, &sv.ClientUUIDPrefix, &sv.ClientUUIDKind,
			&sv.BytesIn, &sv.BytesOut)
		if err != nil {
			return nil, fmt.Errorf("store: scan activity: %w", err)
		}
		sv.SessionID = id
		sv.StartedAt = sv.StartedAt.UTC()
		if sv.EndedAt != nil {
			ended := sv.EndedAt.UTC()
			sv.EndedAt = &ended
		}
		sv.Stage = store.Stage(stage)
		row.IP = ip
		row.Coords = coordsOf(lat, lon)
		row.Session = sv
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: activity: %w", err)
	}
	return out, nil
}

// UniqueSources counts the distinct addresses with a handshake at or after since, excluding
// suppressed addresses.
func (s *Store) UniqueSources(ctx context.Context, since time.Time) (int64, error) {
	const query = `
SELECT count(DISTINCT e.ip)
FROM events e
WHERE e.event = 'handshake' AND e.ts >= $1
  AND NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = e.ip)`

	var n int64
	if err := s.pool.QueryRow(ctx, query, since.UTC()).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: unique sources: %w", err)
	}
	return n, nil
}
