package postgres

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"
	"unicode/utf8"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// recomputeBotsSQL sets the derived fields of the given bots from their sessions and events: the
// first start, the last event, the session count, the furthest stage, the last brand, the 20 most
// recent distinct usernames, most recent first, and the byte sums of the sessions. Bots without
// sessions are left alone.
const recomputeBotsSQL = `
UPDATE bots AS b
SET first_seen = d.first_seen,
    last_seen  = d.last_seen,
    sessions   = d.sessions,
    max_stage  = d.max_stage,
    last_brand = d.last_brand,
    usernames  = d.usernames,
    bytes_in   = d.bytes_in,
    bytes_out  = d.bytes_out
FROM (
  SELECT ids.ip,
         agg.first_seen,
         agg.sessions,
         agg.max_stage,
         COALESCE((SELECT max(e.ts) FROM events e WHERE e.ip = ids.ip), agg.first_seen) AS last_seen,
         (SELECT s.brand FROM sessions s
           WHERE s.ip = ids.ip AND s.brand IS NOT NULL
           ORDER BY s.started_at DESC, s.session_id DESC
           LIMIT 1) AS last_brand,
         ARRAY(
           SELECT u.username FROM (
             SELECT s.username, max(s.started_at) AS last_used
             FROM sessions s
             WHERE s.ip = ids.ip AND s.username IS NOT NULL
             GROUP BY s.username
             ORDER BY max(s.started_at) DESC, s.username
             LIMIT 20
           ) u
           ORDER BY u.last_used DESC, u.username
         ) AS usernames,
         agg.bytes_in,
         agg.bytes_out
  FROM unnest($1::inet[]) AS ids (ip)
  CROSS JOIN LATERAL (
    SELECT min(s.started_at) AS first_seen,
           count(*)::integer AS sessions,
           max(s.stage) AS max_stage,
           sum(s.bytes_in)::bigint AS bytes_in,
           sum(s.bytes_out)::bigint AS bytes_out
    FROM sessions s
    WHERE s.ip = ids.ip
  ) agg
  WHERE agg.sessions > 0
) d
WHERE b.ip = d.ip`

// Retention statements. Each deletes at most $2 rows older than $1 and returns the addresses of the
// rows it removed. Events go first, because sessions cannot be deleted while events reference them.
const (
	deleteEventsChunkSQL = `
DELETE FROM events
WHERE id IN (SELECT e.id FROM events e WHERE e.ts < $1 LIMIT $2)
RETURNING ip`

	deleteSessionsChunkSQL = `
DELETE FROM sessions
WHERE session_id IN (
  SELECT s.session_id FROM sessions s
  WHERE s.started_at < $1
    AND NOT EXISTS (SELECT 1 FROM events e WHERE e.session_id = s.session_id)
  LIMIT $2)
RETURNING ip`

	deleteOffensesChunkSQL = `
DELETE FROM rate_limit_offenses
WHERE id IN (
  SELECT o.id FROM rate_limit_offenses o
  WHERE COALESCE(o.released_at, o.ban_until) < $1
  LIMIT $2)
RETURNING ip`

	deleteBotsChunkSQL = `
DELETE FROM bots
WHERE ip IN (
  SELECT b.ip FROM bots b
  WHERE b.last_seen < $1
    AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.ip = b.ip)
  LIMIT $2)`
)

// Suppression statements, run in one transaction in this order.
const (
	insertSuppressionSQL     = "INSERT INTO suppressed_ips (ip, reason) VALUES ($1, $2) ON CONFLICT (ip) DO NOTHING"
	deleteSuppressedEvents   = "DELETE FROM events WHERE ip = $1"
	deleteSuppressedSessions = "DELETE FROM sessions WHERE ip = $1"
	deleteSuppressedBot      = "DELETE FROM bots WHERE ip = $1"
)

// recomputeBots runs recomputeBotsSQL for the given addresses. ips should be distinct.
func recomputeBots(ctx context.Context, q querier, ips []netip.Addr) error {
	if len(ips) == 0 {
		return nil
	}
	if _, err := q.Exec(ctx, recomputeBotsSQL, ips); err != nil {
		return fmt.Errorf("store: recompute bots: %w", err)
	}
	return nil
}

// Retain deletes events and sessions that occurred or started before cutoff, then bots that have no
// sessions left and were last seen before cutoff. Each chunk is one statement of at most chunk rows;
// the events and sessions of a chunk are deleted together with the recomputation of the derived
// fields of the bots they belonged to, so a stopped run leaves no stale bot fields.
func (s *Store) Retain(ctx context.Context, cutoff time.Time, chunk int) (store.RetentionResult, error) {
	var res store.RetentionResult
	if chunk <= 0 {
		return res, errors.New("store: retention chunk must be positive")
	}
	cutoff = cutoff.UTC()

	for {
		n, err := s.retainChunk(ctx, deleteEventsChunkSQL, cutoff, chunk)
		if err != nil {
			return res, err
		}
		res.Events += n
		if n < int64(chunk) {
			break
		}
	}
	for {
		n, err := s.retainChunk(ctx, deleteSessionsChunkSQL, cutoff, chunk)
		if err != nil {
			return res, err
		}
		res.Sessions += n
		if n < int64(chunk) {
			break
		}
	}
	for {
		n, err := s.retainChunk(ctx, deleteOffensesChunkSQL, cutoff, chunk)
		if err != nil {
			return res, err
		}
		res.Offenses += n
		if n < int64(chunk) {
			break
		}
	}
	for {
		tag, err := s.pool.Exec(ctx, deleteBotsChunkSQL, cutoff, chunk)
		if err != nil {
			return res, fmt.Errorf("store: retain bots: %w", err)
		}
		res.Bots += tag.RowsAffected()
		if tag.RowsAffected() < int64(chunk) {
			break
		}
	}
	return res, nil
}

// retainChunk runs one chunk delete in its own transaction, recomputes the bots it touched, and
// reports how many rows it removed.
func (s *Store) retainChunk(ctx context.Context, deleteSQL string, cutoff time.Time, chunk int) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("store: begin retention chunk: %w", err)
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, deleteSQL, cutoff, chunk)
	if err != nil {
		return 0, fmt.Errorf("store: retention delete: %w", err)
	}
	var ips []netip.Addr
	for rows.Next() {
		var ip netip.Addr
		if err := rows.Scan(&ip); err != nil {
			rows.Close()
			return 0, fmt.Errorf("store: scan retention delete: %w", err)
		}
		ips = append(ips, ip)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("store: retention delete: %w", err)
	}
	if err := recomputeBots(ctx, tx, sortedUnique(ips)); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("store: commit retention chunk: %w", err)
	}
	return int64(len(ips)), nil
}

// Suppress records the address in suppressed_ips and deletes its events, sessions and bot row in one
// transaction. The reason is stored but never returned or included in an error.
func (s *Store) Suppress(ctx context.Context, ip netip.Addr, reason string) (store.SuppressResult, error) {
	var res store.SuppressResult
	if !ip.IsValid() {
		return res, errors.New("store: suppression needs a valid address")
	}
	if n := utf8.RuneCountInString(reason); n < 1 || n > 200 {
		return res, errors.New("store: suppression reason must be 1 to 200 characters")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("store: begin suppression: %w", err)
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, insertSuppressionSQL, ip, reason)
	if err != nil {
		return res, fmt.Errorf("store: insert suppression: %w", err)
	}
	res.AlreadySuppressed = tag.RowsAffected() == 0

	tag, err = tx.Exec(ctx, deleteSuppressedEvents, ip)
	if err != nil {
		return res, fmt.Errorf("store: delete events of suppressed address: %w", err)
	}
	res.Events = tag.RowsAffected()

	tag, err = tx.Exec(ctx, deleteSuppressedSessions, ip)
	if err != nil {
		return res, fmt.Errorf("store: delete sessions of suppressed address: %w", err)
	}
	res.Sessions = tag.RowsAffected()

	tag, err = tx.Exec(ctx, deleteSuppressedBot, ip)
	if err != nil {
		return res, fmt.Errorf("store: delete bot of suppressed address: %w", err)
	}
	res.Bots = tag.RowsAffected()

	if err := tx.Commit(ctx); err != nil {
		return store.SuppressResult{}, fmt.Errorf("store: commit suppression: %w", err)
	}
	return res, nil
}
