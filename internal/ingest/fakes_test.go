package ingest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// base is the fixed time of every cycle test.
var base = time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)

// ago returns the time d before base.
func ago(d time.Duration) time.Time { return base.Add(-d) }

const (
	sessionA = "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182"
	sessionB = "3c2d1e0f-1a2b-4c3d-8e4f-5a6b7c8d9e0f"
	addrA    = "192.0.2.10"
	addrB    = "198.51.100.20"
)

// line returns a Loki entry of a Lanius record. The attributes are a handshake-free base from
// address addrA and session sessionA, with extra applied on top; a nil value in extra removes
// the key.
func line(at time.Time, event string, extra map[string]any) loki.Entry {
	attrs := map[string]any{
		ingest.AttrEvent:     event,
		ingest.AttrAddress:   addrA,
		ingest.AttrSessionID: sessionA,
	}
	for k, v := range extra {
		if v == nil {
			delete(attrs, k)
			continue
		}
		attrs[k] = v
	}
	raw, err := json.Marshal(map[string]any{
		"body":       event,
		"severity":   "INFO",
		"attributes": attrs,
		"resources":  map[string]any{"service.name": "lanius"},
	})
	if err != nil {
		panic(err)
	}
	return loki.Entry{Time: at, Line: string(raw)}
}

// fakeLoki answers QueryRange from reply, which receives the number of the call, from 1.
type fakeLoki struct {
	mu       sync.Mutex
	reply    func(call int, req loki.Request) ([]loki.Entry, error)
	requests []loki.Request
}

func (f *fakeLoki) QueryRange(_ context.Context, req loki.Request) ([]loki.Entry, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	call := len(f.requests)
	f.mu.Unlock()
	return f.reply(call, req)
}

// Requests returns the requests received so far.
func (f *fakeLoki) Requests() []loki.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]loki.Request(nil), f.requests...)
}

// pages answers the first calls with the given pages in order, and with no lines afterwards.
func pages(ps ...[]loki.Entry) *fakeLoki {
	return &fakeLoki{reply: func(call int, _ loki.Request) ([]loki.Entry, error) {
		if call <= len(ps) {
			return ps[call-1], nil
		}
		return nil, nil
	}}
}

// always answers every call with the same page.
func always(page []loki.Entry) *fakeLoki {
	return &fakeLoki{reply: func(int, loki.Request) ([]loki.Entry, error) { return page, nil }}
}

// fixedLeader always answers with the same lock result.
type fixedLeader struct{ held bool }

func (l fixedLeader) Acquire(context.Context) (bool, error) { return l.held, nil }

// recordingStore keeps every batch that was written. Its writeErr is returned by the next
// WriteBatch call only, and that call writes nothing.
type recordingStore struct {
	store.Store
	batches  []store.Batch
	writeErr error
}

func (s *recordingStore) WriteBatch(ctx context.Context, b store.Batch) (store.WriteResult, error) {
	if err := s.writeErr; err != nil {
		s.writeErr = nil
		return store.WriteResult{}, err
	}
	s.batches = append(s.batches, b)
	return s.Store.WriteBatch(ctx, b)
}

// signalClock reports the duration of every timer on waits, so that a test can wait for the
// loop to block without polling the clock.
type signalClock struct {
	*clock.Fake
	waits chan time.Duration
}

func newSignalClock(start time.Time) *signalClock {
	return &signalClock{Fake: clock.NewFake(start), waits: make(chan time.Duration, 100)}
}

// After registers the timer with the fake clock and reports its duration.
func (c *signalClock) After(d time.Duration) <-chan time.Time {
	ch := c.Fake.After(d)
	c.waits <- d
	return ch
}

// syncBuffer is a log destination that tests can read while the loop writes to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
