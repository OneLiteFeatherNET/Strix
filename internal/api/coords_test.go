package api_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// coordsGeo returns the geo data of an address with coordinates from an earlier database build.
func coordsGeo(lat, lon float64) *store.Geo {
	built := testNow.Add(-time.Hour)
	return &store.Geo{Coords: &store.Coordinates{Lat: lat, Lon: lon}, CoordsBuiltAt: &built}
}

// seedLocatedBot stores one session of a bot at ip, located at lat and lon, seen minutesAgo minutes ago.
func seedLocatedBot(t *testing.T, st store.Store, n int, ip string, lat, lon float64, minutesAgo int) {
	t.Helper()
	seed(t, st, fixtureSession{n: n, ip: ip, started: minutesBefore(minutesAgo), stage: store.StagePing, geo: coordsGeo(lat, lon)})
}

func TestBotListRowCarriesCoordinatesAsNumbers(t *testing.T) {
	h := newHarness(t)
	seedLocatedBot(t, h.mem, 1, "203.0.113.7", 60.2, 24.9, 5)
	seedLocatedBot(t, h.mem, 2, "203.0.113.8", 60.0, 24.0, 6)

	body := string(okBody(t, get(t, h.h, "/v1/bots")))
	if !strings.Contains(body, `"lat":60.2,"lon":24.9`) {
		t.Fatalf("bot list does not carry 60.2 and 24.9 as JSON numbers: %s", body)
	}
	if !strings.Contains(body, `"lat":60,"lon":24}`) {
		t.Fatalf("whole degrees are not written without a decimal: %s", body)
	}
}

func TestBotWithoutCoordinatesWritesNullInBotViews(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "198.51.100.9", minutesBefore(5)))

	detail := string(okBody(t, get(t, h.h, "/v1/bots/198.51.100.9")))
	if !strings.Contains(detail, `"lat":null,"lon":null`) {
		t.Fatalf("bot detail of a bot without coordinates lacks null: %s", detail)
	}
	list := string(okBody(t, get(t, h.h, "/v1/bots")))
	if !strings.Contains(list, `"lat":null,"lon":null`) {
		t.Fatalf("bot list of a bot without coordinates lacks null: %s", list)
	}
}

func TestBotDetailCarriesCoordinates(t *testing.T) {
	h := newHarness(t)
	seedLocatedBot(t, h.mem, 1, "203.0.113.7", 48.1, 11.6, 5)

	detail := string(okBody(t, get(t, h.h, "/v1/bots/203.0.113.7")))
	if !strings.Contains(detail, `"lat":48.1,"lon":11.6`) {
		t.Fatalf("bot detail lacks the coordinates: %s", detail)
	}
}

func TestActivityItemCarriesCoordinates(t *testing.T) {
	h := newHarness(t)
	seedLocatedBot(t, h.mem, 1, "203.0.113.7", 52.5, 13.4, 5)

	activity := string(okBody(t, get(t, h.h, "/v1/activity")))
	if !strings.Contains(activity, `"lat":52.5,"lon":13.4`) {
		t.Fatalf("activity item lacks the coordinates: %s", activity)
	}
}

// mapAPI is an API over one store with a fake clock at testNow.
type mapAPI struct {
	clk *clock.Fake
	h   http.Handler
}

func newMapAPI(t *testing.T, st store.Store) mapAPI {
	t.Helper()
	clk := clock.NewFake(testNow)
	srv := api.New(api.Options{
		Store:          st,
		Stats:          echoStats(clk),
		Clock:          clk,
		AllowedOrigins: []string{testOrigin},
	})
	return mapAPI{clk: clk, h: srv.Handler()}
}

func TestMapDefaultRangeIs24h(t *testing.T) {
	st := &mapStore{Store: storetest.NewMemory()}
	api := newMapAPI(t, st)

	rec := get(t, api.h, "/v1/map")
	requireStatus(t, rec, http.StatusOK)
	if got := decodeObject(t, rec)["range"]; got != "24h" {
		t.Fatalf("range = %v, want 24h", got)
	}
	if got, want := st.lastCutoff(), testNow.Add(-24*time.Hour); !got.Equal(want) {
		t.Fatalf("cutoff = %v, want %v", got, want)
	}
}

func TestMapKeysAreExactAndPointsCarryTheContract(t *testing.T) {
	h := newHarness(t)
	seedLocatedBot(t, h.mem, 1, "203.0.113.7", 60.2, 24.9, 5)

	rec := get(t, h.h, "/v1/map?range=7d")
	requireStatus(t, rec, http.StatusOK)
	top := decodeObject(t, rec)
	requireKeys(t, "map", top, "generatedAt", "range", "points")
	if top["range"] != "7d" {
		t.Fatalf("range = %v, want 7d", top["range"])
	}
	points, ok := top["points"].([]any)
	if !ok || len(points) != 1 {
		t.Fatalf("points = %v, want one point", top["points"])
	}
	requireKeys(t, "map point", points[0].(map[string]any), "lat", "lon", "bots", "sessions", "lastSeen")
}

func TestMapResponseCarriesNoAddress(t *testing.T) {
	h := newHarness(t)
	seedLocatedBot(t, h.mem, 1, "203.0.113.7", 60.2, 24.9, 5)

	rec := get(t, h.h, "/v1/map?range=7d")
	requireStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), "203.0.113.7") {
		t.Fatalf("map response carries an address: %s", rec.Body.String())
	}
}

func TestMapSuccessIsPubliclyCachedForFiveMinutes(t *testing.T) {
	api := newMapAPI(t, &mapStore{Store: storetest.NewMemory()})

	rec := get(t, api.h, "/v1/map")
	requireStatus(t, rec, http.StatusOK)
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Fatalf("Cache-Control = %q, want public, max-age=300", got)
	}
}

func TestMapRejectsInvalidRangeWithoutCallingTheStore(t *testing.T) {
	for _, target := range []string{"/v1/map?range=1h", "/v1/map?range=", "/v1/map?range=24h&range=7d"} {
		t.Run(target, func(t *testing.T) {
			st := &mapStore{Store: storetest.NewMemory()}
			api := newMapAPI(t, st)

			requireJSONError(t, get(t, api.h, target), http.StatusBadRequest)
			if n := st.mapCalls.Load(); n != 0 {
				t.Fatalf("store was called %d times for an invalid range", n)
			}
		})
	}
}

func TestMapPassesTheRangeCutoffToTheStore(t *testing.T) {
	cases := []struct {
		target string
		back   time.Duration
	}{
		{"/v1/map?range=7d", 7 * 24 * time.Hour},
		{"/v1/map?range=30d", 30 * 24 * time.Hour},
	}
	for _, c := range cases {
		t.Run(c.target, func(t *testing.T) {
			st := &mapStore{Store: storetest.NewMemory()}
			api := newMapAPI(t, st)

			requireStatus(t, get(t, api.h, c.target), http.StatusOK)
			if got, want := st.lastCutoff(), testNow.Add(-c.back); !got.Equal(want) {
				t.Fatalf("cutoff = %v, want %v", got, want)
			}
		})
	}
}

func TestMapResultIsCachedForFiveMinutes(t *testing.T) {
	st := &mapStore{Store: storetest.NewMemory()}
	api := newMapAPI(t, st)

	requireStatus(t, get(t, api.h, "/v1/map?range=24h"), http.StatusOK)
	api.clk.Advance(4 * time.Minute)
	requireStatus(t, get(t, api.h, "/v1/map?range=24h"), http.StatusOK)
	if n := st.mapCalls.Load(); n != 1 {
		t.Fatalf("store calls within the window = %d, want 1", n)
	}

	api.clk.Advance(61 * time.Second)
	requireStatus(t, get(t, api.h, "/v1/map?range=24h"), http.StatusOK)
	if n := st.mapCalls.Load(); n != 2 {
		t.Fatalf("store calls after the window = %d, want 2", n)
	}
}

func TestMapConcurrentRequestsShareOneStoreCall(t *testing.T) {
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	st := &mapStore{Store: storetest.NewMemory(), gate: gate, entered: entered}
	api := newMapAPI(t, st)

	const requests = 5
	codes := make(chan int, requests)
	var wg sync.WaitGroup
	send := func() {
		defer wg.Done()
		codes <- get(t, api.h, "/v1/map?range=7d").Code
	}
	wg.Add(1)
	go send()
	<-entered // the first computation is inside the store
	for range requests - 1 {
		wg.Add(1)
		go send()
	}
	close(gate)
	wg.Wait()
	close(codes)

	for code := range codes {
		if code != http.StatusOK {
			t.Fatalf("concurrent request status = %d, want 200", code)
		}
	}
	if n := st.mapCalls.Load(); n != 1 {
		t.Fatalf("store calls = %d for %d concurrent requests, want 1", n, requests)
	}
}

func TestMapServesTheLastGoodResultWhenARefreshFails(t *testing.T) {
	st := &mapStore{Store: storetest.NewMemory()}
	api := newMapAPI(t, st)

	first := decodeObject(t, get(t, api.h, "/v1/map?range=24h"))
	api.clk.Advance(6 * time.Minute)
	st.setFail(errStoreDown)
	rec := get(t, api.h, "/v1/map?range=24h")

	requireStatus(t, rec, http.StatusOK)
	if got := decodeObject(t, rec)["generatedAt"]; got != first["generatedAt"] {
		t.Fatalf("generatedAt = %v, want the original %v", got, first["generatedAt"])
	}
}

func TestMapAnswers503WithoutLeakingWhenNothingIsKnown(t *testing.T) {
	st := &mapStore{Store: storetest.NewMemory(), fail: errStoreDown}
	api := newMapAPI(t, st)

	rec := get(t, api.h, "/v1/map")
	requireJSONError(t, rec, http.StatusServiceUnavailable)
	if strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("503 body leaks the store error: %s", rec.Body.String())
	}
}

func TestMapFailuresAreNotCached(t *testing.T) {
	st := &mapStore{Store: storetest.NewMemory(), fail: errStoreDown}
	api := newMapAPI(t, st)

	requireJSONError(t, get(t, api.h, "/v1/map"), http.StatusServiceUnavailable)
	// The shared cache waits out its backoff after a failed fetch before it fetches again. The 503
	// was never stored as a value, so the next fetch after the backoff can succeed.
	st.setFail(nil)
	api.clk.Advance(31 * time.Second)
	requireStatus(t, get(t, api.h, "/v1/map"), http.StatusOK)
}

func TestMapKeepsOneResultPerRange(t *testing.T) {
	st := &mapStore{Store: storetest.NewMemory()}
	api := newMapAPI(t, st)
	targets := []string{"/v1/map?range=24h", "/v1/map?range=7d", "/v1/map?range=30d"}

	for range 2 {
		for _, target := range targets {
			requireStatus(t, get(t, api.h, target), http.StatusOK)
		}
	}
	if n := st.mapCalls.Load(); n != 3 {
		t.Fatalf("store calls = %d for three ranges asked twice, want 3", n)
	}
}

func TestMapWritesThePointsInTheStoreOrder(t *testing.T) {
	st := &mapStore{Store: storetest.NewMemory(), points: []store.MapPoint{
		{Lat: 48.1, Lon: 11.6, Bots: 1, Sessions: 1, LastSeen: testNow},
		{Lat: 60.2, Lon: 24.9, Bots: 9, Sessions: 9, LastSeen: testNow},
	}}
	api := newMapAPI(t, st)

	points := decodeObject(t, get(t, api.h, "/v1/map"))["points"].([]any)
	if first := points[0].(map[string]any)["lat"]; first != 48.1 {
		t.Fatalf("first point lat = %v, want the store order 48.1", first)
	}
}

// mapStore wraps a store and answers MapPoints itself. It counts the calls and records the last
// cutoff. When gate is set, a call announces itself on entered and then waits for gate. When fail is
// set, a call returns it; when points is set, a call returns them.
type mapStore struct {
	store.Store
	mapCalls atomic.Int32
	gate     chan struct{}
	entered  chan struct{}
	points   []store.MapPoint

	mu     sync.Mutex
	fail   error
	cutoff time.Time
}

// MapPoints implements store.Store.
func (m *mapStore) MapPoints(ctx context.Context, cutoff time.Time, limit int) ([]store.MapPoint, error) {
	m.mapCalls.Add(1)
	m.mu.Lock()
	m.cutoff = cutoff
	fail := m.fail
	m.mu.Unlock()
	if m.gate != nil {
		m.entered <- struct{}{}
		<-m.gate
	}
	if fail != nil {
		return nil, fail
	}
	if m.points != nil {
		return m.points, nil
	}
	return m.Store.MapPoints(ctx, cutoff, limit)
}

// lastCutoff returns the cutoff of the last MapPoints call.
func (m *mapStore) lastCutoff() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cutoff
}

// setFail makes the following calls fail with err, or succeed when err is nil.
func (m *mapStore) setFail(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail = err
}
