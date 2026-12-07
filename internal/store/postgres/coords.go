package postgres

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// Coordinate statements (openspec add-bot-coordinates, design.md, "Backfill" and "Public contract").
const (
	// backfillCandidatesSQL selects the public bots whose coordinates are unset or built before the
	// running database, in address order. The backfill takes at most one batch of them per run.
	backfillCandidatesSQL = `
SELECT b.ip FROM bots b
WHERE (b.coords_built_at IS NULL OR b.coords_built_at < $1)
  AND ` + notSuppressed + `
ORDER BY b.ip
LIMIT $2`

	// coordsSetSQL writes the coordinates of the backfill in one statement. It applies the same rule as
	// the ingestion upsert, so a newer write that ran in between is not overwritten by an older one.
	coordsSetSQL = `
UPDATE bots AS b
SET lat = x.lat::numeric(3,1),
    lon = x.lon::numeric(4,1),
    coords_built_at = x.built
FROM unnest($1::inet[], $2::float8[], $3::float8[], $4::timestamptz[]) AS x (ip, lat, lon, built)
WHERE b.ip = x.ip
  AND (b.coords_built_at IS NULL OR b.coords_built_at < x.built)`

	// mapPointsSQL aggregates the public bots with coordinates and a session since the cutoff, by the
	// rounded coordinate pair. A bot counts at its current coordinates only. Sessions count only when
	// they started at or after the cutoff.
	mapPointsSQL = `
SELECT b.lat::float8, b.lon::float8,
       count(DISTINCT b.ip)::integer,
       count(s.session_id)::integer,
       max(s.started_at)
FROM bots b
JOIN sessions s ON s.ip = b.ip AND s.started_at >= $1
WHERE b.lat IS NOT NULL AND b.lon IS NOT NULL
  AND ` + notSuppressed + `
GROUP BY b.lat, b.lon
ORDER BY count(DISTINCT b.ip) DESC, b.lat ASC, b.lon ASC
LIMIT $2`
)

// coordsOf returns the coordinates of two nullable columns, or nil unless both are set.
func coordsOf(lat, lon *float64) *store.Coordinates {
	if lat == nil || lon == nil {
		return nil
	}
	return &store.Coordinates{Lat: *lat, Lon: *lon}
}

// coordsColumns returns the coordinate columns of the batch's bots, one element per address. A nil
// element writes NULL: the bot has no entry, or the lookup did not run for it.
func coordsColumns(ips []netip.Addr, geo map[netip.Addr]store.Geo) (lats, lons []*float64, built []*time.Time) {
	lats = make([]*float64, len(ips))
	lons = make([]*float64, len(ips))
	built = make([]*time.Time, len(ips))
	for i, ip := range ips {
		g := geo[ip]
		if g.Coords != nil {
			lat, lon := g.Coords.Lat, g.Coords.Lon
			lats[i], lons[i] = &lat, &lon
		}
		if g.CoordsBuiltAt != nil {
			t := g.CoordsBuiltAt.UTC()
			built[i] = &t
		}
	}
	return lats, lons, built
}

// BackfillCandidates returns up to limit public bots whose coordinates are unset or built before built,
// in address order.
func (s *Store) BackfillCandidates(ctx context.Context, built time.Time, limit int) ([]netip.Addr, error) {
	if limit < 0 {
		return nil, errNegativeLimit
	}
	rows, err := s.pool.Query(ctx, backfillCandidatesSQL, built.UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("store: backfill candidates: %w", err)
	}
	ips, err := scanAddrs(rows)
	if err != nil {
		return nil, fmt.Errorf("store: backfill candidates: %w", err)
	}
	return ips, nil
}

// SetCoordinates writes the updates in one transaction and returns the number of bots changed. Each
// update applies only where the stored build is unset or older than its BuiltAt.
func (s *Store) SetCoordinates(ctx context.Context, updates []store.CoordsUpdate) (int, error) {
	if len(updates) == 0 {
		return 0, nil
	}
	n := len(updates)
	ips := make([]netip.Addr, n)
	lats := make([]*float64, n)
	lons := make([]*float64, n)
	built := make([]time.Time, n)
	for i, u := range updates {
		ips[i] = u.IP
		built[i] = u.BuiltAt.UTC()
		if u.Coords != nil {
			lat, lon := u.Coords.Lat, u.Coords.Lon
			lats[i], lons[i] = &lat, &lon
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("store: begin coordinates: %w", err)
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, coordsSetSQL, ips, lats, lons, built)
	if err != nil {
		return 0, fmt.Errorf("store: set coordinates: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("store: commit coordinates: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// MapPoints returns up to limit map points since cutoff, sorted by bots descending, then latitude and
// longitude ascending.
func (s *Store) MapPoints(ctx context.Context, cutoff time.Time, limit int) ([]store.MapPoint, error) {
	if limit < 0 {
		return nil, errNegativeLimit
	}
	rows, err := s.pool.Query(ctx, mapPointsSQL, cutoff.UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("store: map points: %w", err)
	}
	defer rows.Close()
	out := make([]store.MapPoint, 0)
	for rows.Next() {
		var p store.MapPoint
		if err := rows.Scan(&p.Lat, &p.Lon, &p.Bots, &p.Sessions, &p.LastSeen); err != nil {
			return nil, fmt.Errorf("store: scan map point: %w", err)
		}
		p.LastSeen = p.LastSeen.UTC()
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: map points: %w", err)
	}
	return out, nil
}
