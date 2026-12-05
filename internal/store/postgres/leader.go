package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
)

// leaderLockKey is the advisory lock that makes one replica the ingester: the ASCII bytes of "Strix"
// followed by 0x02. The migration runner uses another key.
const leaderLockKey int64 = 0x537472697802

// errConnect is returned instead of the driver error, which may echo the database URL.
var errConnect = errors.New("connect to the database failed")

// Leader holds the ingestion lock on its own connection, outside the pool. The lock lasts as long as
// the connection: when the process or the connection dies, PostgreSQL releases it and another
// replica can acquire it on its next call.
type Leader struct {
	databaseURL string

	mu   sync.Mutex
	conn *pgx.Conn
}

// NewLeader returns a Leader for the database at databaseURL. It does not connect until Acquire.
func NewLeader(databaseURL string) *Leader {
	return &Leader{databaseURL: databaseURL}
}

// Acquire reports whether this leader holds the lock after the call. It connects on first use and
// checks the connection on every call. When the check fails it reconnects and reports false, because
// the lock was lost with the old connection; the next call tries to take it again.
func (l *Leader) Acquire(ctx context.Context) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.conn == nil {
		if err := l.connect(ctx); err != nil {
			return false, err
		}
	} else if err := l.conn.Ping(ctx); err != nil {
		l.drop(ctx)
		if err := l.connect(ctx); err != nil {
			return false, err
		}
		return false, nil
	}

	var held bool
	if err := l.conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", leaderLockKey).Scan(&held); err != nil {
		l.drop(ctx)
		return false, fmt.Errorf("try leader lock: %w", err)
	}
	return held, nil
}

// Close releases the lock and closes the connection. The lock is released explicitly, so that a
// standby can acquire it as soon as Close returns.
func (l *Leader) Close(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.conn == nil {
		return nil
	}
	conn := l.conn
	l.conn = nil
	// The unlock may fail on a dead connection; closing it releases the lock on the server anyway.
	_, _ = conn.Exec(ctx, "SELECT pg_advisory_unlock_all()")
	if err := conn.Close(ctx); err != nil {
		return fmt.Errorf("close database connection: %w", err)
	}
	return nil
}

// connect opens the dedicated connection.
func (l *Leader) connect(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, l.databaseURL)
	if err != nil {
		return errConnect
	}
	l.conn = conn
	return nil
}

// drop closes the connection after a failure and forgets it.
func (l *Leader) drop(ctx context.Context) {
	if l.conn != nil {
		_ = l.conn.Close(ctx)
		l.conn = nil
	}
}
