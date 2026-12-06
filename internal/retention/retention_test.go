package retention_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/retention"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

const day = 24 * time.Hour

var now = time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)

const (
	sessionKeep = "11111111-1111-4111-8111-111111111111"
	sessionOld  = "22222222-2222-4222-8222-222222222222"
	sessionGone = "33333333-3333-4333-8333-333333333333"
)

// mustWrite writes a batch and fails the test on error.
func mustWrite(t *testing.T, st store.Store, b store.Batch) {
	t.Helper()
	if _, err := st.WriteBatch(context.Background(), b); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestSweepKeepsAnEventOf364DaysAndDeletesAnEventOf366Days(t *testing.T) {
	ctx := context.Background()
	st := storetest.NewMemory()
	ip := netip.MustParseAddr("203.0.113.7")
	mustWrite(t, st, store.Batch{
		Sessions: []store.SessionUpdate{
			{SessionID: sessionKeep, IP: ip, StartedAt: now.Add(-364 * day), Stage: store.StagePing},
			{SessionID: sessionOld, IP: ip, StartedAt: now.Add(-366 * day), Stage: store.StagePing},
		},
		Events: []store.Event{
			{DedupKey: []byte("keep"), SessionID: sessionKeep, IP: ip, Time: now.Add(-364 * day), Kind: ingest.EventHandshake},
			{DedupKey: []byte("old"), SessionID: sessionOld, IP: ip, Time: now.Add(-366 * day), Kind: ingest.EventHandshake},
		},
	})

	job := &retention.Job{Store: st, Clock: clock.NewFake(now), Logger: quietLogger()}
	res, err := job.Sweep(ctx)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if res.Events != 1 || res.Sessions != 1 || res.Bots != 0 {
		t.Errorf("deleted events, sessions, bots = %d, %d, %d; want 1, 1, 0", res.Events, res.Sessions, res.Bots)
	}

	detail, ok, err := st.BotDetail(ctx, ip, 20, 200, store.OffenseWindow{})
	if err != nil || !ok {
		t.Fatalf("BotDetail: ok %v, err %v", ok, err)
	}
	if len(detail.Sessions) != 1 || detail.Sessions[0].SessionID != sessionKeep {
		t.Fatalf("retained sessions = %+v, want only the 364-day session", detail.Sessions)
	}
	events := detail.Sessions[0].Events
	if len(events) != 1 || !events[0].Time.Equal(now.Add(-364*day)) {
		t.Errorf("retained events = %+v, want the 364-day event", events)
	}
}

func TestSweepRemovesBotsWithoutRemainingSessions(t *testing.T) {
	ctx := context.Background()
	st := storetest.NewMemory()
	gone := netip.MustParseAddr("192.0.2.44")
	kept := netip.MustParseAddr("203.0.113.7")
	mustWrite(t, st, store.Batch{
		Sessions: []store.SessionUpdate{
			{SessionID: sessionGone, IP: gone, StartedAt: now.Add(-400 * day), Stage: store.StagePing},
			{SessionID: sessionKeep, IP: kept, StartedAt: now.Add(-day), Stage: store.StagePing},
		},
		Events: []store.Event{
			{DedupKey: []byte("gone"), SessionID: sessionGone, IP: gone, Time: now.Add(-400 * day), Kind: ingest.EventHandshake},
			{DedupKey: []byte("kept"), SessionID: sessionKeep, IP: kept, Time: now.Add(-day), Kind: ingest.EventHandshake},
		},
	})

	job := &retention.Job{Store: st, Clock: clock.NewFake(now), Logger: quietLogger()}
	res, err := job.Sweep(ctx)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if res.Bots != 1 {
		t.Errorf("deleted bots = %d, want 1", res.Bots)
	}
	if _, ok, _ := st.BotDetail(ctx, gone, 20, 200, store.OffenseWindow{}); ok {
		t.Error("the bot without retained sessions is still stored")
	}
	if _, ok, _ := st.BotDetail(ctx, kept, 20, 200, store.OffenseWindow{}); !ok {
		t.Error("the bot with a recent session was deleted")
	}
}

// countingStore counts Retain calls and reports each call on signal. Its first call fails when
// fail is set.
type countingStore struct {
	store.Store
	mu     sync.Mutex
	calls  int
	fail   error
	signal chan struct{}
}

func (s *countingStore) Retain(ctx context.Context, cutoff time.Time, chunk int) (store.RetentionResult, error) {
	s.mu.Lock()
	s.calls++
	first := s.calls == 1
	s.mu.Unlock()
	s.signal <- struct{}{}
	if first && s.fail != nil {
		return store.RetentionResult{}, s.fail
	}
	return s.Store.Retain(ctx, cutoff, chunk)
}

func (s *countingStore) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// signalClock reports the duration of every timer on waits.
type signalClock struct {
	*clock.Fake
	waits chan time.Duration
}

func (c *signalClock) After(d time.Duration) <-chan time.Time {
	ch := c.Fake.After(d)
	c.waits <- d
	return ch
}

// syncBuffer is a log destination that the test can read while the loop writes to it.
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

func TestRunSweepsOncePerIntervalAndKeepsSweepingAfterAFailure(t *testing.T) {
	clk := &signalClock{Fake: clock.NewFake(now), waits: make(chan time.Duration, 100)}
	st := &countingStore{
		Store:  storetest.NewMemory(),
		fail:   errors.New("disk full"),
		signal: make(chan struct{}, 100),
	}
	logs := &syncBuffer{}
	job := &retention.Job{
		Store:    st,
		Clock:    clk,
		Logger:   slog.New(slog.NewTextHandler(logs, nil)),
		Interval: day,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- job.Run(ctx) }()

	// The first sweep runs at once and fails. Each later sweep follows one interval of the clock.
	for sweep := 1; sweep <= 3; sweep++ {
		<-st.signal
		if got := <-clk.waits; got != day {
			t.Fatalf("wait after sweep %d = %v, want %v", sweep, got, day)
		}
		if sweep < 3 {
			clk.Advance(day)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run returned %v, want nil after cancel", err)
	}
	if n := st.Calls(); n != 3 {
		t.Errorf("Retain calls = %d, want 3", n)
	}
	out := logs.String()
	if n := strings.Count(out, "retention sweep failed"); n != 1 {
		t.Errorf("failed sweep logged %d times, want 1", n)
	}
	if n := strings.Count(out, "retention sweep done"); n != 2 {
		t.Errorf("successful sweeps logged %d times, want 2", n)
	}
}
