package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/stats"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// testNow is the fixed time of every test. Tests advance the fake clock explicitly.
var testNow = time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)

// testOrigin is the one origin on the CORS allowlist of the harness.
const testOrigin = "https://launchpad.example.org"

// errStoreDown is a store failure whose text must never reach a client.
var errStoreDown = errors.New("dial postgres://api:hunter2@db.internal:5432: connection refused")

func ptr[T any](v T) *T { return &v }

// fakeStats is a statistics builder that counts its calls and answers with fn.
type fakeStats struct {
	calls atomic.Int32
	fn    func(ctx context.Context, r stats.RangeSpec) (stats.Document, error)
}

// Build implements api.StatisticsBuilder.
func (f *fakeStats) Build(ctx context.Context, r stats.RangeSpec) (stats.Document, error) {
	f.calls.Add(1)
	return f.fn(ctx, r)
}

// echoStats returns a builder whose document carries the range name, the series step of the
// range and the generation time of clk, so that a test can see which range was built.
func echoStats(clk clock.Clock) *fakeStats {
	return &fakeStats{fn: func(_ context.Context, r stats.RangeSpec) (stats.Document, error) {
		return stats.Document{
			GeneratedAt: clk.Now().UTC().Format(time.RFC3339),
			Range:       r.Name,
			Series:      stats.Series{Step: r.StepName, Points: []stats.Point{}},
			Totals:      stats.Totals{Handshakes: 100, StatusPings: 70},
		}, nil
	}}
}

// spyStore wraps a store and counts its bot-view reads. When fail is set, the reads return it. When
// gate is set, Groups waits until the gate is closed before it reads.
type spyStore struct {
	store.Store
	listCalls     atomic.Int32
	detailCalls   atomic.Int32
	activityCalls atomic.Int32
	groupCalls    atomic.Int32
	fail          error
	gate          chan struct{}

	mu        sync.Mutex
	lastBot   store.BotFilter   // the filter of the last ListBots call
	lastGroup store.GroupFilter // the filter of the last Groups call
}

// ListBots implements store.Store.
func (s *spyStore) ListBots(ctx context.Context, f store.BotFilter) ([]store.BotRow, error) {
	s.listCalls.Add(1)
	s.mu.Lock()
	s.lastBot = f
	s.mu.Unlock()
	if s.fail != nil {
		return nil, s.fail
	}
	return s.Store.ListBots(ctx, f)
}

// Groups implements store.Store.
func (s *spyStore) Groups(ctx context.Context, f store.GroupFilter) ([]store.GroupRow, error) {
	s.groupCalls.Add(1)
	s.mu.Lock()
	s.lastGroup = f
	s.mu.Unlock()
	if s.gate != nil {
		<-s.gate
	}
	if s.fail != nil {
		return nil, s.fail
	}
	return s.Store.Groups(ctx, f)
}

// lastBotFilter returns the filter of the last ListBots call.
func (s *spyStore) lastBotFilter() store.BotFilter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastBot
}

// lastGroupFilter returns the filter of the last Groups call.
func (s *spyStore) lastGroupFilter() store.GroupFilter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastGroup
}

// BotDetail implements store.Store.
func (s *spyStore) BotDetail(ctx context.Context, ip netip.Addr, sessionLimit, eventLimit int, w store.OffenseWindow) (store.BotDetail, bool, error) {
	s.detailCalls.Add(1)
	if s.fail != nil {
		return store.BotDetail{}, false, s.fail
	}
	return s.Store.BotDetail(ctx, ip, sessionLimit, eventLimit, w)
}

// Activity implements store.Store.
func (s *spyStore) Activity(ctx context.Context, limit int) ([]store.ActivityRow, error) {
	s.activityCalls.Add(1)
	if s.fail != nil {
		return nil, s.fail
	}
	return s.Store.Activity(ctx, limit)
}

// harness is one API under test with its own clock, store and statistics builder.
type harness struct {
	clk   *clock.Fake
	mem   *storetest.Memory
	spy   *spyStore
	stats *fakeStats
	srv   *api.Server
	h     http.Handler
}

// newHarness builds an API with a fresh store, the echo statistics builder and the test origin
// on the allowlist. The server is not ready until MarkReady is called on it.
func newHarness(t *testing.T) *harness {
	t.Helper()
	clk := clock.NewFake(testNow)
	mem := storetest.NewMemory()
	spy := &spyStore{Store: mem}
	st := echoStats(clk)
	srv := api.New(api.Options{
		Store:          spy,
		Stats:          st,
		Clock:          clk,
		AllowedOrigins: []string{testOrigin},
	})
	return &harness{clk: clk, mem: mem, spy: spy, stats: st, srv: srv, h: srv.Handler()}
}

// do sends one request through the handler. Header pairs follow the method and target.
func do(t *testing.T, h http.Handler, method, target string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// get sends a GET request through the handler.
func get(t *testing.T, h http.Handler, target string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, http.MethodGet, target, headers...)
}

// requireStatus fails the test unless rec has the wanted status. The body is part of the message.
func requireStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, want, rec.Body.String())
	}
}

// decodeObject decodes the body of rec as a JSON object.
func decodeObject(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body is not a JSON object: %v; body = %s", err, rec.Body.String())
	}
	return out
}

// requireJSONError checks the error contract: status as wanted, a JSON body with an error text and
// Cache-Control no-store.
func requireJSONError(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	requireStatus(t, rec, want)
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("error Content-Type = %q, want application/json; charset=utf-8", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("error Cache-Control = %q, want no-store", got)
	}
	body := decodeObject(t, rec)
	msg, ok := body["error"].(string)
	if !ok || msg == "" {
		t.Errorf("error body = %s, want an object with a non-empty error text", rec.Body.String())
	}
}

// sessionID returns the canonical identifier of test session n.
func sessionID(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

// fixtureSession describes one session and its events for seed.
type fixtureSession struct {
	n          int
	ip         string
	started    time.Time
	stage      store.Stage
	username   *string
	brand      *string
	server     *string
	protocol   *string
	intent     *string
	clientUUID *string
	clientKind *string
	ended      *time.Time
	duration   *int32
	bytesIn    *int64
	bytesOut   *int64
	geo        *store.Geo
	events     []fixtureEvent
}

// fixtureEvent describes one event of a session.
type fixtureEvent struct {
	at            time.Time
	kind          string
	command       *string
	text          *string
	payloadKind   *string
	payloadSource *string
}

// seed stores the sessions, one batch each, with their events and bot geo data.
func seed(t *testing.T, st store.Store, sessions ...fixtureSession) {
	t.Helper()
	for _, fs := range sessions {
		writeSession(t, st, fs)
	}
}

// writeSession stores one session with its events in one batch.
func writeSession(t *testing.T, st store.Store, fs fixtureSession) {
	t.Helper()
	ip := netip.MustParseAddr(fs.ip)
	id := sessionID(fs.n)
	su := store.SessionUpdate{
		SessionID:       id,
		IP:              ip,
		StartedAt:       fs.started,
		EndedAt:         fs.ended,
		DurationMs:      fs.duration,
		BytesIn:         fs.bytesIn,
		BytesOut:        fs.bytesOut,
		ProtocolVersion: fs.protocol,
		Intent:          fs.intent,
		ServerAddress:   fs.server,
		Username:        fs.username,
		Brand:           fs.brand,
		ClientUUID:      fs.clientUUID,
		ClientUUIDKind:  fs.clientKind,
		Stage:           fs.stage,
	}
	batch := store.Batch{Sessions: []store.SessionUpdate{su}}
	for i, e := range fs.events {
		batch.Events = append(batch.Events, store.Event{
			DedupKey:      []byte(fmt.Sprintf("%s#%d", id, i)),
			SessionID:     id,
			IP:            ip,
			Time:          e.at,
			Kind:          e.kind,
			Command:       e.command,
			Text:          e.text,
			PayloadKind:   e.payloadKind,
			PayloadSource: e.payloadSource,
		})
	}
	if fs.geo != nil {
		batch.Geo = map[netip.Addr]store.Geo{ip: *fs.geo}
	}
	if _, err := st.WriteBatch(context.Background(), batch); err != nil {
		t.Fatalf("WriteBatch(session %d): %v", fs.n, err)
	}
}

// minutesBefore returns testNow moved back by n minutes.
func minutesBefore(n int) time.Time {
	return testNow.Add(-time.Duration(n) * time.Minute)
}

// simpleSession returns a session with one handshake at its start, for fixtures that only need
// bots to exist with a last-seen time.
func simpleSession(n int, ip string, started time.Time) fixtureSession {
	return fixtureSession{
		n:       n,
		ip:      ip,
		started: started,
		stage:   store.StagePing,
		events:  []fixtureEvent{{at: started, kind: "handshake"}},
	}
}
