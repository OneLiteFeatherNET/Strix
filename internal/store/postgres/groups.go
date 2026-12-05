package postgres

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// groupSortColumns maps a group ordering to its column in the aggregate of a group statement.
var groupSortColumns = map[store.GroupSort]string{
	store.GroupSortBots:     "bots",
	store.GroupSortSessions: "sessions",
	store.GroupSortLastSeen: "last_seen",
}

// asnGroupsQuery groups the visible bot rows by ASN. The organisation of a group is the as_org of its
// newest bot that has one: a lateral probe per group, which uses bots_asn_idx. The group with a NULL
// ASN finds no bot in the probe and so has no organisation. The sort column comes from the fixed map
// above; the limit is the only parameter. The key sorts with the C collation, so it is compared as bytes.
const asnGroupsQuery = `
SELECT g.key, g.bots, g.sessions, g.first_seen, g.last_seen, g.max_stage, o.as_org
FROM (
  SELECT COALESCE(a.asn::text, 'unknown') AS key, a.asn, a.bots, a.sessions, a.first_seen, a.last_seen, a.max_stage
  FROM (
    SELECT b.asn, count(*) AS bots, sum(b.sessions) AS sessions, min(b.first_seen) AS first_seen,
           max(b.last_seen) AS last_seen, max(b.max_stage) AS max_stage
    FROM bots b
    WHERE NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = b.ip)
    GROUP BY b.asn
  ) a
) g
LEFT JOIN LATERAL (
  SELECT b.as_org
  FROM bots b
  WHERE b.asn = g.asn AND b.as_org IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = b.ip)
  ORDER BY b.last_seen DESC, b.ip DESC
  LIMIT 1
) o ON true
ORDER BY g.%[1]s DESC, g.key COLLATE "C" ASC
LIMIT $1`

// countryGroupsQuery groups the visible bot rows by country. A group has no organisation name.
const countryGroupsQuery = `
SELECT g.key, g.bots, g.sessions, g.first_seen, g.last_seen, g.max_stage, NULL::text AS as_org
FROM (
  SELECT COALESCE(b.country::text, 'unknown') AS key, count(*) AS bots, sum(b.sessions) AS sessions,
         min(b.first_seen) AS first_seen, max(b.last_seen) AS last_seen, max(b.max_stage) AS max_stage
  FROM bots b
  WHERE NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = b.ip)
  GROUP BY 1
) g
ORDER BY g.%[1]s DESC, g.key COLLATE "C" ASC
LIMIT $1`

// protocolGroupsQuery groups the sessions of the visible bots by protocol version. Only a canonical
// decimal integer is a version; any other value, and a missing one, is the unknown group. A bot counts
// once in each group it has a session in; its first, last and stage figures are the bot's own.
const protocolGroupsQuery = `
WITH hit AS (
  SELECT CASE WHEN s.protocol_version ~ '^(0|-?[1-9][0-9]{0,8})$' THEN s.protocol_version ELSE 'unknown' END AS key,
         b.ip, b.first_seen, b.last_seen, b.max_stage
  FROM sessions s
  JOIN bots b ON b.ip = s.ip
  WHERE NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = b.ip)
)
SELECT key, count(DISTINCT ip) AS bots, count(*) AS sessions, min(first_seen) AS first_seen,
       max(last_seen) AS last_seen, max(max_stage) AS max_stage, NULL::text AS as_org
FROM hit
GROUP BY key
ORDER BY %[1]s DESC, key COLLATE "C" ASC
LIMIT $1`

// Groups returns up to f.Limit groups of the visible bots, ordered by f.Sort descending and then by
// key ascending as bytes. Suppressed addresses are not counted in any field.
func (s *Store) Groups(ctx context.Context, f store.GroupFilter) ([]store.GroupRow, error) {
	sortColumn, ok := groupSortColumns[f.Sort]
	if !ok {
		return nil, fmt.Errorf("store: unknown group sort %q", string(f.Sort))
	}
	if f.Limit < 0 {
		return nil, errNegativeLimit
	}

	var query string
	switch f.By {
	case store.GroupByASN:
		query = fmt.Sprintf(asnGroupsQuery, sortColumn)
	case store.GroupByCountry:
		query = fmt.Sprintf(countryGroupsQuery, sortColumn)
	case store.GroupByProtocol:
		query = fmt.Sprintf(protocolGroupsQuery, sortColumn)
	default:
		return nil, fmt.Errorf("store: unknown grouping %q", string(f.By))
	}

	rows, err := s.pool.Query(ctx, query, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("store: groups: %w", err)
	}
	defer rows.Close()

	out := []store.GroupRow{}
	for rows.Next() {
		row, err := scanGroup(rows, f.By)
		if err != nil {
			return nil, fmt.Errorf("store: scan group: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: groups: %w", err)
	}
	return out, nil
}

// scanGroup reads one row of a group statement. The network and protocol fields come from the key,
// which the statements build from canonical values only.
func scanGroup(r scanner, by store.GroupBy) (store.GroupRow, error) {
	var (
		row      store.GroupRow
		bots     int64
		sessions int64
		first    time.Time
		last     time.Time
		stage    int16
		org      *string
	)
	if err := r.Scan(&row.Key, &bots, &sessions, &first, &last, &stage, &org); err != nil {
		return store.GroupRow{}, err
	}
	row.Bots = int(bots)
	row.Sessions = int(sessions)
	row.FirstSeen = first.UTC()
	row.LastSeen = last.UTC()
	row.MaxStage = store.Stage(stage)

	if row.Key != store.GroupKeyUnknown {
		switch by {
		case store.GroupByASN:
			n, err := strconv.ParseInt(row.Key, 10, 32)
			if err != nil {
				return store.GroupRow{}, fmt.Errorf("asn key %q: %w", row.Key, err)
			}
			row.ASN = int32Ptr(int32(n))
			row.ASOrg = org
		case store.GroupByCountry:
			key := row.Key
			row.Country = &key
		case store.GroupByProtocol:
			n, err := strconv.ParseInt(row.Key, 10, 32)
			if err != nil {
				return store.GroupRow{}, fmt.Errorf("protocol key %q: %w", row.Key, err)
			}
			row.ProtocolVersion = int32Ptr(int32(n))
		}
	}
	return row, nil
}

// int32Ptr returns a pointer to v.
func int32Ptr(v int32) *int32 { return &v }
