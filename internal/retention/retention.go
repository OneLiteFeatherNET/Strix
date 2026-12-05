// Package retention deletes events, sessions and bot profiles older than the fixed retention window.
package retention

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// Job runs the retention sweep. A zero value takes the defaults named in the field comments.
type Job struct {
	Store    store.Store
	Clock    clock.Clock   // default clock.System{}
	Logger   *slog.Logger  // default slog.Default()
	Interval time.Duration // default 24h
	Chunk    int           // rows per delete chunk, default 10000
}

const (
	defaultInterval = 24 * time.Hour
	defaultChunk    = 10000
)

func (j *Job) clk() clock.Clock {
	if j.Clock == nil {
		return clock.System{}
	}
	return j.Clock
}

func (j *Job) logger() *slog.Logger {
	if j.Logger == nil {
		return slog.Default()
	}
	return j.Logger
}

func (j *Job) interval() time.Duration {
	if j.Interval <= 0 {
		return defaultInterval
	}
	return j.Interval
}

func (j *Job) chunk() int {
	if j.Chunk <= 0 {
		return defaultChunk
	}
	return j.Chunk
}

// Sweep deletes everything that started or occurred before now minus store.RetentionWindow. It
// logs the counts and returns them.
func (j *Job) Sweep(ctx context.Context) (store.RetentionResult, error) {
	cutoff := j.clk().Now().Add(-store.RetentionWindow)
	res, err := j.Store.Retain(ctx, cutoff, j.chunk())
	if err != nil {
		return res, fmt.Errorf("retain: %w", err)
	}
	j.logger().Info("retention sweep done",
		"cutoff", cutoff,
		"events", res.Events,
		"sessions", res.Sessions,
		"bots", res.Bots)
	return res, nil
}

// Run sweeps at once and then once per interval until ctx is done. A failed sweep is logged and
// the next one runs on schedule.
func (j *Job) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		if _, err := j.Sweep(ctx); err != nil && ctx.Err() == nil {
			j.logger().Error("retention sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-j.clk().After(j.interval()):
		}
	}
	return nil
}
