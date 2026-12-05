package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/activity"
	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/stats"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// guard bounds every wait of a test. It only ever fails a test that would hang; a passing test
// never reaches it.
const guard = 10 * time.Second

// testNow is the fixed time of the fake clock.
var testNow = time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)

// syncBuffer is a bytes.Buffer that the service and the test may use from different goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write implements io.Writer.
func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns everything written so far.
func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// notifyClock is a fake clock that reports every After call on waits. A test waits for the service
// to reach a point by receiving from waits, so no test needs a sleep.
type notifyClock struct {
	*clock.Fake
	waits chan time.Duration
}

// newNotifyClock returns a fake clock at testNow with room for every wait of one test.
func newNotifyClock() *notifyClock {
	return &notifyClock{Fake: clock.NewFake(testNow), waits: make(chan time.Duration, 256)}
}

// After reports the duration on waits and returns the fake timer.
func (c *notifyClock) After(d time.Duration) <-chan time.Time {
	c.waits <- d
	return c.Fake.After(d)
}

// awaitWait receives from the clock's waits until a wait of exactly d has been requested.
func awaitWait(t *testing.T, c *notifyClock, d time.Duration) {
	t.Helper()
	timeout := time.After(guard)
	for {
		select {
		case got := <-c.waits:
			if got == d {
				return
			}
		case <-timeout:
			t.Fatalf("the service did not wait %v on the clock", d)
		}
	}
}

// okStats is a statistics builder that answers at once.
type okStats struct{}

// Build implements api.StatisticsBuilder.
func (okStats) Build(_ context.Context, r stats.RangeSpec) (stats.Document, error) {
	return stats.Document{Range: r.Name}, nil
}

// blockingStats is a statistics builder whose calls wait until they are released or their
// context ends. Each call reports itself on entered.
type blockingStats struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

// newBlockingStats returns a builder that holds every call until unblock, which the test cleanup
// also calls.
func newBlockingStats(t *testing.T) *blockingStats {
	t.Helper()
	b := &blockingStats{entered: make(chan struct{}, 8), release: make(chan struct{})}
	t.Cleanup(b.unblock)
	return b
}

// unblock releases every held call. It is safe to call more than once.
func (b *blockingStats) unblock() {
	b.once.Do(func() { close(b.release) })
}

// Build implements api.StatisticsBuilder.
func (b *blockingStats) Build(ctx context.Context, r stats.RangeSpec) (stats.Document, error) {
	b.entered <- struct{}{}
	select {
	case <-b.release:
		return stats.Document{Range: r.Name}, nil
	case <-ctx.Done():
		return stats.Document{}, ctx.Err()
	}
}

// fakeLeader is the ingestion lock. It counts its calls; held is what Acquire reports. When busy is
// set, Close records whether a Loki query was running at that moment.
type fakeLeader struct {
	held            bool
	busy            *atomic.Bool
	acquire         atomic.Int32
	closes          atomic.Int32
	closedWhileBusy atomic.Bool
}

// Acquire implements Leader.
func (l *fakeLeader) Acquire(context.Context) (bool, error) {
	l.acquire.Add(1)
	return l.held, nil
}

// Close implements Leader.
func (l *fakeLeader) Close(context.Context) error {
	l.closes.Add(1)
	if l.busy != nil && l.busy.Load() {
		l.closedWhileBusy.Store(true)
	}
	return nil
}

// fakeLoki answers the first query with lines and every later query with nothing. With hold set,
// the first query waits until hold is closed, whatever its context says, and busy is true meanwhile.
type fakeLoki struct {
	lines   []loki.Entry
	hold    <-chan struct{}
	entered chan struct{} // receives once, on the first query; may be nil
	calls   atomic.Int32
	busy    atomic.Bool
}

// QueryRange implements ingest.LokiQuerier.
func (l *fakeLoki) QueryRange(_ context.Context, _ loki.Request) ([]loki.Entry, error) {
	n := l.calls.Add(1)
	if n == 1 && l.entered != nil {
		l.entered <- struct{}{}
	}
	if n == 1 && l.hold != nil {
		l.busy.Store(true)
		<-l.hold
		l.busy.Store(false)
		return nil, nil
	}
	if n == 1 {
		return l.lines, nil
	}
	return nil, nil
}

// fixture chooses the collaborators of one service run. A nil field takes the default named in
// its comment.
type fixture struct {
	migrate func(ctx context.Context, attempt int) error // nil: succeeds at once
	stats   api.StatisticsBuilder                        // nil: okStats
	loki    *fakeLoki                                    // nil: no lines
	leader  *fakeLeader                                  // nil: a leader that holds the lock
	notify  activity.Source                              // nil: no activity listener
}

// running is one started service with its listener, its clock and its fakes.
type running struct {
	t          *testing.T
	clk        *notifyClock
	logs       *syncBuffer
	leader     *fakeLeader
	loki       *fakeLoki
	pools      *atomic.Int32
	migrations *atomic.Int32
	addr       string
	url        string
	client     *http.Client
	cancel     context.CancelFunc
	finished   chan struct{}
	err        error // valid once finished is closed
}

// start runs Serve on a loopback listener with fakes built from f. The cleanup cancels the
// service and waits for it to return.
func start(t *testing.T, f fixture) *running {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	r := &running{
		t:          t,
		clk:        newNotifyClock(),
		logs:       &syncBuffer{},
		leader:     f.leader,
		loki:       f.loki,
		pools:      &atomic.Int32{},
		migrations: &atomic.Int32{},
		addr:       ln.Addr().String(),
		finished:   make(chan struct{}),
		client: &http.Client{
			Timeout:   guard,
			Transport: &http.Transport{DisableKeepAlives: true},
		},
	}
	r.url = "http://" + r.addr
	if r.leader == nil {
		r.leader = &fakeLeader{held: true}
	}
	if r.loki == nil {
		r.loki = &fakeLoki{}
	}
	statsBuilder := f.stats
	if statsBuilder == nil {
		statsBuilder = okStats{}
	}
	migrate := f.migrate
	if migrate == nil {
		migrate = func(context.Context, int) error { return nil }
	}

	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	deps := Deps{
		Listener: ln,
		Store:    storetest.NewMemory(),
		Stats:    statsBuilder,
		Migrate: func(ctx context.Context) error {
			return migrate(ctx, int(r.migrations.Add(1)))
		},
		Leader:         r.leader,
		Loki:           r.loki,
		ClosePool:      func() { r.pools.Add(1) },
		Job:            "lanius",
		IngestInterval: 30 * time.Second,
		Clock:          r.clk,
		Notify:         f.notify,
		Logger:         slog.New(slog.NewJSONHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	go func() {
		r.err = Serve(ctx, deps)
		close(r.finished)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.finished:
		case <-time.After(guard):
			t.Error("Serve did not return after cancellation")
		}
	})
	return r
}

// wait returns the error of Serve once it has returned, and fails the test when it does not return
// within the guard.
func (r *running) wait() error {
	r.t.Helper()
	select {
	case <-r.finished:
		return r.err
	case <-time.After(guard):
		r.t.Fatal("Serve did not return")
		return nil
	}
}

// status sends one GET request and returns its status code. The body is drained and discarded.
func (r *running) status(path string) int {
	r.t.Helper()
	code, _ := r.get(path)
	return code
}

// get sends one GET request and returns its status code and body.
func (r *running) get(path string) (int, []byte) {
	r.t.Helper()
	resp, err := r.client.Get(r.url + path)
	if err != nil {
		r.t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Fatalf("read %s: %v", path, err)
	}
	return resp.StatusCode, body
}

// logRecords decodes every JSON line of a log buffer.
func logRecords(t *testing.T, logs string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %v", err)
		}
		out = append(out, rec)
	}
	return out
}

// recordsWithMessage returns the log records whose msg is msg.
func recordsWithMessage(t *testing.T, logs string, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, rec := range logRecords(t, logs) {
		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}
	return out
}
