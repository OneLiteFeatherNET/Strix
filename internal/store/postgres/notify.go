package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// BotsChannel is the LISTEN/NOTIFY channel on which the ingester announces the bots it changed. The
// payload is the address of the bot.
const BotsChannel = "strix_bots"

// Fixed errors of the notify source. They never carry driver text, which can echo the connection
// string.
var (
	errListenConnect = errors.New("listen: connect to the database failed")
	errListenStart   = errors.New("listen: LISTEN failed")
	errListenLost    = errors.New("listen: connection is not open")
)

// NotifySource is the dedicated LISTEN connection of one replica. It is not taken from the pool,
// because a pooled connection returns to the pool after each query and would lose its LISTEN.
type NotifySource struct {
	databaseURL string
	conn        *pgx.Conn
}

// NewNotifySource returns a source for the database at databaseURL. It does not connect until Connect.
func NewNotifySource(databaseURL string) *NotifySource {
	return &NotifySource{databaseURL: databaseURL}
}

// Connect opens the connection and runs LISTEN on the bots channel.
func (s *NotifySource) Connect(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, s.databaseURL)
	if err != nil {
		return errListenConnect
	}
	if _, err := conn.Exec(ctx, "LISTEN "+BotsChannel); err != nil {
		_ = conn.Close(ctx)
		return errListenStart
	}
	s.conn = conn
	return nil
}

// Wait blocks until a notification arrives, ctx ends or the connection fails, and returns the payload.
func (s *NotifySource) Wait(ctx context.Context) (string, error) {
	if s.conn == nil {
		return "", errListenLost
	}
	n, err := s.conn.WaitForNotification(ctx)
	if err != nil {
		return "", errListenLost
	}
	return n.Payload, nil
}

// Close closes the connection. It is safe to call without a connection.
func (s *NotifySource) Close(ctx context.Context) error {
	if s.conn == nil {
		return nil
	}
	conn := s.conn
	s.conn = nil
	return conn.Close(ctx)
}
