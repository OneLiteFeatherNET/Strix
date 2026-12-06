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

// Rate-limit statements (openspec track-rate-limit-and-traffic, design.md, decisions 3, 6 and 11).
const (
	// rateLimitStatesSQL returns, for each address, its open offense whose ban is after $2 (if any)
	// and the number of its offenses detected after $3. Each address yields one row.
	rateLimitStatesSQL = `
SELECT x.ip, a.detected_at, a.ban_until, c.n
FROM unnest($1::inet[]) AS x (ip)
CROSS JOIN LATERAL (
  SELECT count(*)::integer AS n FROM rate_limit_offenses o WHERE o.ip = x.ip AND o.detected_at > $3
) c
LEFT JOIN LATERAL (
  SELECT o.detected_at, o.ban_until FROM rate_limit_offenses o
  WHERE o.ip = x.ip AND o.released_at IS NULL AND o.ban_until > $2
  LIMIT 1
) a ON true`

	openOffensesSQL = `
SELECT id, ip, detected_at, offense_number, ban_until, released_at, released_by
FROM rate_limit_offenses WHERE released_at IS NULL ORDER BY ip`

	// lockOffenseSQL serialises the offense numbering of one address within a transaction, so that two
	// concurrent detections of one address cannot both count the same earlier offenses.
	lockOffenseSQL = "SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))"

	// priorDetectionsSQL returns the detections of an address inside the lookback window before $2.
	priorDetectionsSQL = `
SELECT detected_at FROM rate_limit_offenses
WHERE ip = $1 AND detected_at > $2 AND detected_at <= $3`

	insertOffenseSQL = `
INSERT INTO rate_limit_offenses (ip, detected_at, offense_number, ban_until)
VALUES ($1, $2, $3, $4)
RETURNING id`

	releaseOffenseSQL = `
UPDATE rate_limit_offenses SET released_at = $2, released_by = $3
WHERE ip = $1 AND released_at IS NULL`

	rateLimitedSourcesSQL = `
SELECT count(*) FROM rate_limit_offenses o
WHERE o.released_at IS NULL AND o.ban_until > $1
  AND NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = o.ip)`

	trafficSinceSQL = `
SELECT sum(s.bytes_in)::bigint, sum(s.bytes_out)::bigint
FROM sessions s
WHERE s.started_at >= $1
  AND NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = s.ip)`
)

// rateLimitState is the rate-limit state of one address at a window.
type rateLimitState struct {
	active   *store.ActiveBan
	offenses int
}

// rateLimitStates returns the state of each address in ips, keyed by address.
func rateLimitStates(ctx context.Context, q querier, ips []netip.Addr, w store.OffenseWindow) (map[netip.Addr]rateLimitState, error) {
	out := make(map[netip.Addr]rateLimitState, len(ips))
	if len(ips) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, rateLimitStatesSQL, ips, w.Now.UTC(), w.Since.UTC())
	if err != nil {
		return nil, fmt.Errorf("store: read rate-limit state: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			ip       netip.Addr
			detected *time.Time
			until    *time.Time
			n        int
		)
		if err := rows.Scan(&ip, &detected, &until, &n); err != nil {
			return nil, fmt.Errorf("store: scan rate-limit state: %w", err)
		}
		st := rateLimitState{offenses: n}
		if detected != nil && until != nil {
			st.active = &store.ActiveBan{DetectedAt: detected.UTC(), BanUntil: until.UTC()}
		}
		out[ip] = st
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read rate-limit state: %w", err)
	}
	return out, nil
}

// decorateBots sets the rate-limit fields of each bot from its state at the window.
func decorateBots(ctx context.Context, q querier, bots []store.BotRow, w store.OffenseWindow) error {
	ips := make([]netip.Addr, len(bots))
	for i, b := range bots {
		ips[i] = b.IP
	}
	states, err := rateLimitStates(ctx, q, ips, w)
	if err != nil {
		return err
	}
	for i := range bots {
		st := states[bots[i].IP]
		bots[i].ActiveBan = st.active
		bots[i].Offenses = st.offenses
	}
	return nil
}

// OpenOffenses returns every offense whose ban is open, ordered by address.
func (s *Store) OpenOffenses(ctx context.Context) ([]store.Offense, error) {
	rows, err := s.pool.Query(ctx, openOffensesSQL)
	if err != nil {
		return nil, fmt.Errorf("store: read open offenses: %w", err)
	}
	defer rows.Close()
	var out []store.Offense
	for rows.Next() {
		var (
			o        store.Offense
			ip       netip.Addr
			released *time.Time
			by       *string
		)
		if err := rows.Scan(&o.ID, &ip, &o.DetectedAt, &o.OffenseNumber, &o.BanUntil, &released, &by); err != nil {
			return nil, fmt.Errorf("store: scan offense: %w", err)
		}
		o.IP = ip
		o.DetectedAt = o.DetectedAt.UTC()
		o.BanUntil = o.BanUntil.UTC()
		o.ReleasedAt = released
		o.ReleasedBy = by
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read open offenses: %w", err)
	}
	return out, nil
}

// ApplyOffenses releases the given offenses, then records the new ones, in one transaction. The
// offense number of a new offense counts the detections of its address inside the policy's lookback,
// read under a lock on the address.
func (s *Store) ApplyOffenses(ctx context.Context, c store.OffenseChanges) ([]store.Offense, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: begin offenses: %w", err)
	}
	defer tx.Rollback(ctx)

	for _, rel := range c.Releases {
		if _, err := tx.Exec(ctx, releaseOffenseSQL, rel.IP, rel.At.UTC(), rel.By); err != nil {
			return nil, fmt.Errorf("store: release offense: %w", err)
		}
	}

	created := make([]store.Offense, 0, len(c.Opens))
	for _, op := range c.Opens {
		detected := op.DetectedAt.UTC()
		if _, err := tx.Exec(ctx, lockOffenseSQL, op.IP.String()); err != nil {
			return nil, fmt.Errorf("store: lock address: %w", err)
		}
		prior, err := priorDetections(ctx, tx, op.IP, detected.Add(-c.Policy.Lookback), detected)
		if err != nil {
			return nil, err
		}
		n := c.Policy.NumberAt(prior, detected)
		length := c.Policy.Duration(n)
		if op.Fixed > 0 {
			length = op.Fixed
		}
		o := store.Offense{IP: op.IP, DetectedAt: detected, OffenseNumber: n, BanUntil: detected.Add(length)}
		if err := tx.QueryRow(ctx, insertOffenseSQL, op.IP, detected, n, o.BanUntil).Scan(&o.ID); err != nil {
			return nil, fmt.Errorf("store: insert offense: %w", err)
		}
		created = append(created, o)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("store: commit offenses: %w", err)
	}
	return created, nil
}

// priorDetections returns the detections of ip in the half-open window (after, upTo].
func priorDetections(ctx context.Context, q querier, ip netip.Addr, after, upTo time.Time) ([]time.Time, error) {
	rows, err := q.Query(ctx, priorDetectionsSQL, ip, after.UTC(), upTo.UTC())
	if err != nil {
		return nil, fmt.Errorf("store: read detections: %w", err)
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var t time.Time
		if err := rows.Scan(&t); err != nil {
			return nil, fmt.Errorf("store: scan detection: %w", err)
		}
		out = append(out, t.UTC())
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read detections: %w", err)
	}
	return out, nil
}

// RateLimitedSources counts the public addresses with an open offense whose ban is active at now.
func (s *Store) RateLimitedSources(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	if err := s.pool.QueryRow(ctx, rateLimitedSourcesSQL, now.UTC()).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count rate-limited sources: %w", err)
	}
	return n, nil
}

// TrafficSince sums the bytes of the public sessions that started at or after since. Each sum is nil
// when no such session has a value.
func (s *Store) TrafficSince(ctx context.Context, since time.Time) (store.Traffic, error) {
	var in, out *int64
	err := s.pool.QueryRow(ctx, trafficSinceSQL, since.UTC()).Scan(&in, &out)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Traffic{}, nil
	}
	if err != nil {
		return store.Traffic{}, fmt.Errorf("store: sum traffic: %w", err)
	}
	return store.Traffic{BytesIn: in, BytesOut: out}, nil
}

var _ store.OffenseLedger = (*Store)(nil)
