// Package postgres implements store.Store on PostgreSQL with pgx/v5. The schema is created by the
// migrate package; the query shapes follow openspec design.md, section "Query plans".
package postgres

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the PostgreSQL implementation of store.Store.
type Store struct {
	pool *pgxpool.Pool
}

var _ store.Store = (*Store)(nil)

// New returns a Store that uses pool. The schema must already be migrated.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// querier is the subset of pgx.Tx and *pgxpool.Pool that the statements need, so that the same
// statement runs inside a transaction or on its own.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// scanner is the Scan method shared by pgx.Row and pgx.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// notSuppressed is the anti-join that every public read and every ingestion write applies. The
// alias b is the bots table in each statement that uses it.
const notSuppressed = "NOT EXISTS (SELECT 1 FROM suppressed_ips x WHERE x.ip = b.ip)"

// botColumns lists the bot columns in the order scanBot reads them.
const botColumns = "b.ip, b.asn, b.as_org, b.country, b.first_seen, b.last_seen, b.sessions, b.max_stage, b.last_brand, b.usernames, b.bytes_in, b.bytes_out, b.lat::float8, b.lon::float8"

// escapeLike escapes the LIKE metacharacters of user text, so that they match literally.
func escapeLike(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '%', '_':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// botOrderColumn maps a sort key to its column in bots.
func botOrderColumn(key store.SortKey) (string, error) {
	switch key {
	case store.SortLastSeen:
		return "last_seen", nil
	case store.SortFirstSeen:
		return "first_seen", nil
	case store.SortSessions:
		return "sessions", nil
	default:
		return "", fmt.Errorf("store: unknown sort key %q", string(key))
	}
}

// dedupeEvents keeps the first event of every dedup key, in order.
func dedupeEvents(events []store.Event) []store.Event {
	seen := make(map[string]struct{}, len(events))
	out := make([]store.Event, 0, len(events))
	for _, e := range events {
		key := string(e.DedupKey)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}
	return out
}

// mergeSessions folds the updates of one session, in order, into one update. It applies the rules of
// the upsert: the start is the earliest, the stage only moves forward, and every other value is
// replaced when a later update has one. Sessions keep the order of their first update.
func mergeSessions(updates []store.SessionUpdate) []store.SessionUpdate {
	index := make(map[string]int, len(updates))
	out := make([]store.SessionUpdate, 0, len(updates))
	for _, u := range updates {
		i, seen := index[u.SessionID]
		if !seen {
			index[u.SessionID] = len(out)
			out = append(out, u)
			continue
		}
		m := &out[i]
		if u.StartedAt.Before(m.StartedAt) {
			m.StartedAt = u.StartedAt
		}
		if u.EndedAt != nil {
			m.EndedAt = u.EndedAt
		}
		if u.DurationMs != nil {
			m.DurationMs = u.DurationMs
		}
		if u.ProtocolVersion != nil {
			m.ProtocolVersion = u.ProtocolVersion
		}
		if u.Intent != nil {
			m.Intent = u.Intent
		}
		if u.ServerAddress != nil {
			m.ServerAddress = u.ServerAddress
		}
		if u.Username != nil {
			m.Username = u.Username
		}
		if u.Brand != nil {
			m.Brand = u.Brand
		}
		if u.BytesIn != nil {
			m.BytesIn = u.BytesIn
		}
		if u.BytesOut != nil {
			m.BytesOut = u.BytesOut
		}
		if u.ClientUUID != nil {
			m.ClientUUID = u.ClientUUID
			m.ClientUUIDKind = u.ClientUUIDKind
		}
		if u.Stage > m.Stage {
			m.Stage = u.Stage
		}
	}
	return out
}

// sortedUnique returns the distinct addresses in ascending order.
func sortedUnique(addrs []netip.Addr) []netip.Addr {
	seen := make(map[netip.Addr]struct{}, len(addrs))
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if _, ok := seen[a]; ok {
			continue
		}
		seen[a] = struct{}{}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b netip.Addr) int { return a.Compare(b) })
	return out
}

// scanBot reads one row in the order of botColumns, followed by the destinations of identity.
func scanBot(r scanner, identity ...any) (store.BotRow, error) {
	var (
		row      store.BotRow
		ip       netip.Addr
		maxStage int16
		lat, lon *float64
	)
	dest := []any{&ip, &row.ASN, &row.ASOrg, &row.Country, &row.FirstSeen, &row.LastSeen,
		&row.Sessions, &maxStage, &row.LastBrand, &row.Usernames, &row.BytesIn, &row.BytesOut, &lat, &lon}
	err := r.Scan(append(dest, identity...)...)
	if err != nil {
		return store.BotRow{}, err
	}
	row.IP = ip
	row.MaxStage = store.Stage(maxStage)
	row.FirstSeen = row.FirstSeen.UTC()
	row.LastSeen = row.LastSeen.UTC()
	row.Coords = coordsOf(lat, lon)
	return row, nil
}

// clientUUIDPrefixSQL is the first eight hex characters of the client UUID of session s, NULL without one.
const clientUUIDPrefixSQL = "left(replace(s.client_uuid::text, '-', ''), 8)"

// sessionColumns lists the session columns in the order that botSessions and Activity read them. The
// client UUID is published as its first eight characters only, so the full value is never selected.
const sessionColumns = "s.session_id, s.started_at, s.ended_at, s.duration_ms, s.protocol_version, s.intent, s.server_address, s.username, s.brand, s.stage, " + clientUUIDPrefixSQL + ", s.client_uuid_kind, s.bytes_in, s.bytes_out"

// errNegativeLimit reports a limit below zero, which PostgreSQL would reject with a less clear error.
var errNegativeLimit = errors.New("store: limit must not be negative")
