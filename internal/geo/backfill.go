package geo

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// Defaults of the backfill.
const (
	DefaultBackfillBatch    = 500
	DefaultBackfillInterval = 5 * time.Second
)

// CoordsStore is the part of the store that the backfill uses. The store publishes nothing to the
// activity stream through these calls.
type CoordsStore interface {
	BackfillCandidates(ctx context.Context, built time.Time, limit int) ([]netip.Addr, error)
	SetCoordinates(ctx context.Context, updates []store.CoordsUpdate) (int, error)
}

// Leader is the ingestion lock. Only the replica that holds it runs a backfill cycle.
type Leader interface {
	Acquire(ctx context.Context) (bool, error)
}

// Backfill fills the coordinates of stored bots that have none, or that were looked up in an older
// database build. Each cycle selects at most Batch bots in address order, looks them up in process and
// writes them in one transaction. Only the replica that holds the leader lock runs a cycle.
//
// A zero field takes its default: Batch 500, Interval 5 seconds, the system clock and the default logger.
type Backfill struct {
	Store    CoordsStore
	Locator  Locator
	Leader   Leader
	Batch    int
	Interval time.Duration
	Clock    clock.Clock
	Logger   *slog.Logger
}

func (b *Backfill) batch() int {
	if b.Batch <= 0 {
		return DefaultBackfillBatch
	}
	return b.Batch
}

func (b *Backfill) interval() time.Duration {
	if b.Interval <= 0 {
		return DefaultBackfillInterval
	}
	return b.Interval
}

func (b *Backfill) clk() clock.Clock {
	if b.Clock == nil {
		return clock.System{}
	}
	return b.Clock
}

func (b *Backfill) logger() *slog.Logger {
	if b.Logger == nil {
		return slog.Default()
	}
	return b.Logger
}

// Cycle runs one backfill cycle and returns the number of bots it updated. Without the leader lock it
// updates nothing. The log line carries counts only, never a coordinate.
func (b *Backfill) Cycle(ctx context.Context) (int, error) {
	held, err := b.Leader.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("acquire ingestion lock: %w", err)
	}
	if !held {
		return 0, nil
	}

	built := b.Locator.BuildTime()
	addrs, err := b.Store.BackfillCandidates(ctx, built, b.batch())
	if err != nil {
		return 0, fmt.Errorf("select bots for coordinates: %w", err)
	}
	if len(addrs) == 0 {
		return 0, nil
	}

	updates := make([]store.CoordsUpdate, 0, len(addrs))
	for _, ip := range addrs {
		u := store.CoordsUpdate{IP: ip, BuiltAt: built}
		if lat, lon, ok := b.Locator.Lookup(ip); ok {
			u.Coords = &store.Coordinates{Lat: lat, Lon: lon}
		}
		updates = append(updates, u)
	}
	n, err := b.Store.SetCoordinates(ctx, updates)
	if err != nil {
		return 0, fmt.Errorf("write coordinates: %w", err)
	}
	b.logger().Info("coordinates backfilled", "bots", n, "selected", len(addrs))
	return n, nil
}

// Run runs a cycle per interval until ctx is done. A failed cycle is logged and the next one runs on
// time.
func (b *Backfill) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-b.clk().After(b.interval()):
		}
		if _, err := b.Cycle(ctx); err != nil && ctx.Err() == nil {
			b.logger().Warn("coordinate backfill failed", "error", err.Error())
		}
	}
}
