package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/activity"
	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// heartbeat is the interval of the ping comment of the stream.
const heartbeat = 25 * time.Second

// streamWriter is a ResponseWriter for a stream. Each Flush is signalled on flushes, so a test
// waits for the handler to reach a known point instead of sleeping.
type streamWriter struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	body    bytes.Buffer
	flushes chan struct{}
}

func newStreamWriter() *streamWriter {
	return &streamWriter{header: http.Header{}, flushes: make(chan struct{}, 256)}
}

// Header implements http.ResponseWriter.
func (w *streamWriter) Header() http.Header { return w.header }

// WriteHeader implements http.ResponseWriter.
func (w *streamWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = code
	}
}

// Write implements http.ResponseWriter.
func (w *streamWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.Write(p)
}

// Flush implements http.Flusher.
func (w *streamWriter) Flush() { w.flushes <- struct{}{} }

// text returns the body written so far.
func (w *streamWriter) text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.String()
}

// streamHarness is an API server with a real broker on a fake clock.
type streamHarness struct {
	srv    *api.Server
	broker *activity.Broker
	clk    *clock.Fake
	st     *storetest.Memory
}

// newStreamHarness builds the server. trusted lists the proxy networks of the test.
func newStreamHarness(t *testing.T, limits activity.Options, trusted ...netip.Prefix) streamHarness {
	t.Helper()
	clk := clock.NewFake(testNow)
	limits.Clock = clk
	broker := activity.NewBroker(limits)
	t.Cleanup(broker.Close)
	st := storetest.NewMemory()
	srv := api.New(api.Options{
		Store:          st,
		Stats:          echoStats(clk),
		Clock:          clk,
		AllowedOrigins: []string{testOrigin},
		Activity:       broker,
		TrustedProxies: trusted,
	})
	srv.MarkReady()
	return streamHarness{srv: srv, broker: broker, clk: clk, st: st}
}

// streamRequest returns a GET of the stream from peer with the given headers, bound to ctx.
func streamRequest(ctx context.Context, peer string, headers map[string]string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/v1/activity/stream", nil).WithContext(ctx)
	req.RemoteAddr = peer
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

// openStream starts a stream in a goroutine and waits until its headers and retry line are flushed,
// which happens only after the subscription and the heartbeat timer exist. The stream ends when the
// test ends.
func openStream(t *testing.T, h http.Handler, peer string, headers map[string]string) *streamWriter {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	w := newStreamWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(w, streamRequest(ctx, peer, headers))
	}()
	<-w.flushes
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return w
}

// serveNow runs a request that must not open a stream and returns its recorded response.
func serveNow(t *testing.T, h http.Handler, peer string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, streamRequest(t.Context(), peer, headers))
	return rec
}

// assertJSONErrorBody asserts that the body is a JSON object with a non-empty error text.
func assertJSONErrorBody(t *testing.T, body string) {
	t.Helper()
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &e); err != nil || e.Error == "" {
		t.Errorf("body %q is not a JSON error object", body)
	}
}

func TestStreamAnswersEventStreamWithRetryAndNoStoreHeaders(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	w := openStream(t, h.srv.Handler(), "192.0.2.1:4000", nil)

	if w.status != http.StatusOK {
		t.Errorf("status = %d, want 200", w.status)
	}
	checks := map[string]string{
		"Content-Type":      "text/event-stream",
		"Cache-Control":     "no-store",
		"X-Accel-Buffering": "no",
	}
	for name, want := range checks {
		if got := w.header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if got := w.text(); got != "retry: 3000\n\n" {
		t.Errorf("body = %q, want only the retry line", got)
	}
}

func TestStreamRejectsOtherMethodsWith405(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/activity/stream", nil)
	h.srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
	assertJSONErrorBody(t, rec.Body.String())
}

func TestStreamEchoesAnAllowedOriginAndVariesOnIt(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	w := openStream(t, h.srv.Handler(), "192.0.2.1:4000", map[string]string{"Origin": testOrigin})

	if got := w.header.Get("Access-Control-Allow-Origin"); got != testOrigin {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, testOrigin)
	}
	if got := w.header.Get("Vary"); got != "Origin" {
		t.Errorf("Vary = %q, want Origin", got)
	}
}

func TestStreamRejectsADisallowedOriginWith403AndOpensNoStream(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	rec := serveNow(t, h.srv.Handler(), "192.0.2.1:4000", map[string]string{"Origin": "https://example.org"})

	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
	assertJSONErrorBody(t, rec.Body.String())
	if _, err := h.broker.Subscribe(netip.MustParseAddr("192.0.2.1")); err != nil {
		t.Errorf("a stream was opened for the disallowed origin: subscribe error = %v", err)
	}
}

func TestStreamServesARequestWithoutOriginWithoutCORSHeaders(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	w := openStream(t, h.srv.Handler(), "192.0.2.1:4000", nil)

	if w.status != http.StatusOK {
		t.Errorf("status = %d, want 200", w.status)
	}
	if got := w.header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Access-Control-Allow-Origin = %q, want none", got)
	}
}

func TestStreamRejectsTheFifthStreamFromOneAddressWith429(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{MaxStreams: 500, MaxPerAddress: 4})
	for range 4 {
		openStream(t, h.srv.Handler(), "192.0.2.1:4000", nil)
	}

	rec := serveNow(t, h.srv.Handler(), "192.0.2.1:4001", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "30" {
		t.Errorf("Retry-After = %q, want 30", got)
	}
	assertJSONErrorBody(t, rec.Body.String())
}

func TestStreamRejectsTheStreamAboveTheReplicaLimitWith429(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{MaxStreams: 1, MaxPerAddress: 4})
	openStream(t, h.srv.Handler(), "192.0.2.1:4000", nil)

	rec := serveNow(t, h.srv.Handler(), "192.0.2.2:4000", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429 over the replica cap", rec.Code)
	}
}

func TestStreamUsesCFConnectingIPOnlyWhenThePeerIsTrusted(t *testing.T) {
	t.Parallel()
	trusted := netip.MustParsePrefix("10.42.0.0/16")
	h := newStreamHarness(t, activity.Options{MaxStreams: 500, MaxPerAddress: 1}, trusted)

	// From a trusted peer the header names the client: two clients behind one proxy do not collide.
	openStream(t, h.srv.Handler(), "10.42.0.15:4000", map[string]string{"CF-Connecting-IP": "198.51.100.9"})
	if rec := serveNow(t, h.srv.Handler(), "10.42.0.15:4001", map[string]string{"CF-Connecting-IP": "198.51.100.9"}); rec.Code != http.StatusTooManyRequests {
		t.Errorf("second stream of the same client status = %d, want 429", rec.Code)
	}
	openStream(t, h.srv.Handler(), "10.42.0.15:4002", map[string]string{"CF-Connecting-IP": "198.51.100.10"})
}

func TestStreamIgnoresCFConnectingIPFromAnUntrustedPeer(t *testing.T) {
	t.Parallel()
	trusted := netip.MustParsePrefix("10.42.0.0/16")
	h := newStreamHarness(t, activity.Options{MaxStreams: 500, MaxPerAddress: 1}, trusted)

	// The peer 198.51.100.20 is not trusted, so the header is ignored and the peer address counts.
	openStream(t, h.srv.Handler(), "198.51.100.20:4000", map[string]string{"CF-Connecting-IP": "203.0.113.7"})
	rec := serveNow(t, h.srv.Handler(), "198.51.100.20:4001", map[string]string{"CF-Connecting-IP": "203.0.113.8"})
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429: the peer address must count, not the header", rec.Code)
	}
}

func TestStreamSendsOnePingPerHeartbeatInterval(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	w := openStream(t, h.srv.Handler(), "192.0.2.1:4000", nil)

	h.clk.Advance(heartbeat)
	<-w.flushes
	if got := w.text(); strings.Count(got, ": ping\n\n") != 1 {
		t.Errorf("body after one interval = %q, want exactly one ping", got)
	}
	h.clk.Advance(heartbeat)
	<-w.flushes
	if got := w.text(); strings.Count(got, ": ping\n\n") != 2 {
		t.Errorf("body after two intervals = %q, want two pings", got)
	}
}

func TestStreamDataIsTheBotListItemByteForByte(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	ip := netip.MustParseAddr("203.0.113.7")
	seedStreamBot(t, h.st, ip)

	// The loader of the stream and the bot list encode the item the same way.
	items, err := api.NewBotLoader(h.st, nil, api.RateLimitView{}).LoadBots(t.Context(), []netip.Addr{ip})
	if err != nil {
		t.Fatalf("LoadBots: %v", err)
	}
	w := openStream(t, h.srv.Handler(), "192.0.2.1:4000", nil)
	h.broker.Publish(ip, items[ip])
	<-w.flushes

	listRec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/v1/bots", nil))
	var list struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil || len(list.Items) != 1 {
		t.Fatalf("bot list = %q, want one item", listRec.Body.String())
	}

	got := w.text()
	data := botEventData(t, got)
	// The event is the list item plus the two client identity keys, and nothing else.
	var streamItem, listItem map[string]any
	if err := json.Unmarshal(data, &streamItem); err != nil {
		t.Fatalf("stream data %s is not an object: %v", data, err)
	}
	if err := json.Unmarshal(list.Items[0], &listItem); err != nil {
		t.Fatalf("list item %s is not an object: %v", list.Items[0], err)
	}
	delete(streamItem, "clientUuid")
	delete(streamItem, "clientUuidKind")
	if !reflect.DeepEqual(streamItem, listItem) {
		t.Errorf("stream data without the identity keys = %v, want the list item %v", streamItem, listItem)
	}
}

// botEventData returns the data line of the first bot event of a stream body.
func botEventData(t *testing.T, body string) []byte {
	t.Helper()
	_, rest, ok := strings.Cut(body, "\nevent: bot\ndata: ")
	if !ok {
		t.Fatalf("stream body %q has no bot event", body)
	}
	line, _, _ := strings.Cut(rest, "\n")
	return []byte(line)
}

func TestStreamIgnoresLastEventIDAndReplaysNothing(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	ip := netip.MustParseAddr("203.0.113.7")
	// Published before the stream exists: it must not be replayed.
	h.broker.Publish(ip, []byte(`{"ip":"203.0.113.7"}`))

	w := openStream(t, h.srv.Handler(), "192.0.2.1:4000", map[string]string{"Last-Event-ID": "12"})
	if got := w.text(); got != "retry: 3000\n\n" {
		t.Errorf("body = %q, want only the retry line with a Last-Event-ID header", got)
	}
}

func TestStreamAnswers503WithRetryAfterDuringShutdown(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	h.broker.Close()

	rec := serveNow(t, h.srv.Handler(), "192.0.2.1:4000", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "5" {
		t.Errorf("Retry-After = %q, want 5", got)
	}
	assertJSONErrorBody(t, rec.Body.String())
}

func TestStreamReturnsWhenTheBrokerClosesIt(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := newStreamWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.srv.Handler().ServeHTTP(w, streamRequest(ctx, "192.0.2.1:4000", nil))
	}()
	<-w.flushes

	h.broker.CloseStreams()
	<-done // the handler returns without the client going away
}

// seedStreamBot writes one public bot with one session for ip.
func seedStreamBot(t *testing.T, st store.Store, ip netip.Addr) {
	t.Helper()
	ts := testNow.Add(-time.Minute)
	b := store.Batch{
		Sessions: []store.SessionUpdate{{SessionID: "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607101", IP: ip, StartedAt: ts, Stage: store.StagePing}},
		Events:   []store.Event{{DedupKey: []byte("seed"), SessionID: "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607101", IP: ip, Time: ts, Kind: "handshake"}},
	}
	if _, err := st.WriteBatch(context.Background(), b); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
}
