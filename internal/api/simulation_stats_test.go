package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/prom"
	"github.com/OneLiteFeatherNET/Strix/internal/stats"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// simulationMetric is the name every simulation query selects, so the fake Mimir can tell those
// queries from the others.
const simulationMetric = "lanius_simulated_players"

// fakeMimir answers the Prometheus HTTP API from canned results keyed by query text. A query without
// a canned result returns an empty result. Queries of the simulation metric fail with HTTP 500 while
// failSimulation is set. Every simulation query is counted.
type fakeMimir struct {
	mu             sync.Mutex
	vectors        map[string]string // query text -> value of one sample without labels
	matrices       map[string]string // query text -> JSON array of [unixSeconds, "value"] pairs
	failSimulation bool
	simulationHits int
}

// newFakeMimir returns a fake with no canned results.
func newFakeMimir() *fakeMimir {
	return &fakeMimir{vectors: map[string]string{}, matrices: map[string]string{}}
}

// vectorBody returns the Prometheus response of one sample without labels, or no sample for "".
func vectorBody(value string) string {
	if value == "" {
		return `{"status":"success","data":{"resultType":"vector","result":[]}}`
	}
	return `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1796472000,"` + value + `"]}]}}`
}

// ServeHTTP implements http.Handler.
func (m *fakeMimir) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	query := r.URL.Query().Get("query")
	isSimulation := strings.Contains(query, simulationMetric)
	if isSimulation {
		m.simulationHits++
		if m.failSimulation {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/query_range") {
		body := `{"status":"success","data":{"resultType":"matrix","result":[]}}`
		if pairs, ok := m.matrices[query]; ok {
			body = `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":` + pairs + `}]}}`
		}
		_, _ = w.Write([]byte(body))
		return
	}
	_, _ = w.Write([]byte(vectorBody(m.vectors[query])))
}

// simulationHitCount returns how many simulation queries the fake has answered.
func (m *fakeMimir) simulationHitCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.simulationHits
}

// setFailSimulation makes the simulation queries fail or succeed from now on.
func (m *fakeMimir) setFailSimulation(fail bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failSimulation = fail
}

// simulationHarness is an API whose statistics come from a real stats.Service that reads the fake
// Mimir over HTTP. It returns the fake clock, the handler and the fake Mimir.
func simulationHarness(t *testing.T, m *fakeMimir) (*clock.Fake, http.Handler) {
	t.Helper()
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse fake Mimir URL: %v", err)
	}
	clk := clock.NewFake(testNow)
	mem := storetest.NewMemory()
	svc := &stats.Service{
		Prom:   prom.NewClient(base, srv.Client()),
		Unique: mem,
		Job:    "lanius",
		Clock:  clk,
	}
	apiSrv := api.New(api.Options{
		Store:          mem,
		Stats:          svc,
		Clock:          clk,
		AllowedOrigins: []string{testOrigin},
	})
	return clk, apiSrv.Handler()
}

// simulationQueries returns the query texts of the simulation for the range name.
func simulationQueries(name string) (peak, now, interactions string) {
	return `max(max_over_time(lanius_simulated_players{job="lanius"}[` + name + `]))`,
		`max(last_over_time(lanius_simulated_players{job="lanius"}[5m]))`,
		`sum by (kind) (increase(lanius_simulation_interactions_total{job="lanius"}[` + name + `]))`
}

// seedSimulation answers the simulation of the 7d range: 98 at peak, 47 now, 12 mentions.
func seedSimulation(m *fakeMimir) {
	peak, now, interactions := simulationQueries("7d")
	m.vectors[peak] = "98"
	m.vectors[now] = "47"
	m.matrices[`max(max_over_time(lanius_simulated_players{job="lanius"}[6h]))`] = `[[1796472000,"52"],[1796493600,"47"]]`
	m.vectors[interactions] = "12"
}

func TestStatsServesSimulationObjectWhenMimirHasSamples(t *testing.T) {
	m := newFakeMimir()
	seedSimulation(m)
	_, h := simulationHarness(t, m)

	top := decodeAny(t, okBody(t, get(t, h, "/v1/stats?range=7d")))
	sim := nested(t, top, "simulation")
	requireKeys(t, "simulation", sim, "playersNow", "playersPeak", "points", "interactions")
	if got := sim["playersNow"]; got != float64(47) {
		t.Errorf("simulation.playersNow = %v, want 47", got)
	}
	if got := sim["playersPeak"]; got != float64(98) {
		t.Errorf("simulation.playersPeak = %v, want 98", got)
	}
}

func TestStatsSimulationIsNullWhenMimirHasNoSample(t *testing.T) {
	_, h := simulationHarness(t, newFakeMimir())

	rec := get(t, h, "/v1/stats?range=7d")

	requireStatus(t, rec, 200)
	doc := decodeObject(t, rec)
	sim, present := doc["simulation"]
	if !present {
		t.Fatal("response has no simulation key, want simulation: null")
	}
	if sim != nil {
		t.Errorf("simulation = %v, want null when Mimir has no simulation sample", sim)
	}
}

func TestStatsServesLastGoodDocumentWhenSimulationQueryFails(t *testing.T) {
	m := newFakeMimir()
	seedSimulation(m)
	clk, h := simulationHarness(t, m)
	good := decodeObject(t, get(t, h, "/v1/stats?range=7d"))
	clk.Advance(6 * time.Minute)
	m.setFailSimulation(true)

	rec := get(t, h, "/v1/stats?range=7d")

	requireStatus(t, rec, 200)
	if got, want := decodeObject(t, rec)["generatedAt"], good["generatedAt"]; got != want {
		t.Errorf("generatedAt = %v, want the last good document %v", got, want)
	}
}

func TestStatsSimulationFailureWithoutLastGoodIs503(t *testing.T) {
	m := newFakeMimir()
	m.setFailSimulation(true)
	_, h := simulationHarness(t, m)

	rec := get(t, h, "/v1/stats?range=30d")

	requireJSONError(t, rec, http.StatusServiceUnavailable)
	if got := decodeObject(t, rec)["error"]; got != "statistics are temporarily unavailable" {
		t.Errorf("error = %v, want %q", got, "statistics are temporarily unavailable")
	}
}

func TestStatsReusesSimulationWithinFiveMinutes(t *testing.T) {
	m := newFakeMimir()
	seedSimulation(m)
	clk, h := simulationHarness(t, m)
	get(t, h, "/v1/stats?range=7d")
	first := m.simulationHitCount()
	clk.Advance(4 * time.Minute)

	get(t, h, "/v1/stats?range=7d")

	if got := m.simulationHitCount(); got != first {
		t.Errorf("simulation queries after a fresh cache hit = %d, want %d (none new)", got, first)
	}
}

func TestStatsQueriesSimulationAgainAfterFiveMinutes(t *testing.T) {
	m := newFakeMimir()
	seedSimulation(m)
	clk, h := simulationHarness(t, m)
	get(t, h, "/v1/stats?range=7d")
	first := m.simulationHitCount()
	clk.Advance(5*time.Minute + time.Second)

	get(t, h, "/v1/stats?range=7d")

	if got := m.simulationHitCount(); got <= first {
		t.Errorf("simulation queries after the cache expired = %d, want more than %d", got, first)
	}
}

func TestStatsSimulationListsAreEmptyArraysNotNull(t *testing.T) {
	h := newHarness(t)
	h.stats.fn = func(_ context.Context, r stats.RangeSpec) (stats.Document, error) {
		return stats.Document{
			GeneratedAt: testNow.Format(time.RFC3339),
			Range:       r.Name,
			Simulation:  &stats.Simulation{PlayersPeak: 1},
		}, nil
	}

	top := decodeAny(t, okBody(t, get(t, h.h, "/v1/stats?range=7d")))

	sim := nested(t, top, "simulation")
	for _, key := range []string{"points", "interactions"} {
		if got, ok := sim[key].([]any); !ok || got == nil {
			t.Errorf("simulation.%s = %v, want an empty array", key, sim[key])
		}
	}
}
