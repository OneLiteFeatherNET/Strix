package stats

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/prom"
)

// simPointAt returns the simulated point with timestamp t.
func simPointAt(points []SimPoint, t string) (SimPoint, bool) {
	for _, p := range points {
		if p.T == t {
			return p, true
		}
	}
	return SimPoint{}, false
}

// seriesAt returns one range-query series with a single sample at t.
func seriesAt(t time.Time, v float64) []prom.Series {
	return []prom.Series{{Points: []prom.Point{{T: t, V: v}}}}
}

func TestSimulationIsNullWithoutAGaugeSample(t *testing.T) {
	doc := mustBuildWith(t, newFakeProm(), mustRange(t, "7d"))
	if doc.Simulation != nil {
		t.Errorf("simulation = %+v, want nil when Prometheus has no lanius_simulated_players sample", doc.Simulation)
	}
}

func TestSimulationIsAnObjectWhenThePeakIsZero(t *testing.T) {
	r := mustRange(t, "7d")
	f := newFakeProm()
	f.instant[BuildQueries(testJob, r).SimPeak] = []prom.Sample{{Value: 0}}
	doc := mustBuildWith(t, f, r)
	if doc.Simulation == nil {
		t.Fatal("simulation = nil, want an object: a sample of zero players is still a sample")
	}
	if doc.Simulation.PlayersPeak != 0 {
		t.Errorf("simulation.playersPeak = %d, want 0", doc.Simulation.PlayersPeak)
	}
}

func TestSimulationPlayersPeakIsTheLargestSample(t *testing.T) {
	doc := mustBuildWith(t, populatedProm(mustRange(t, "7d")), mustRange(t, "7d"))
	if doc.Simulation == nil {
		t.Fatal("simulation = nil, want an object")
	}
	if doc.Simulation.PlayersPeak != 98 {
		t.Errorf("simulation.playersPeak = %d, want 98", doc.Simulation.PlayersPeak)
	}
}

func TestSimulationPlayersNowIsTheNewestInstantSample(t *testing.T) {
	doc := mustBuildWith(t, populatedProm(mustRange(t, "7d")), mustRange(t, "7d"))
	if doc.Simulation == nil || doc.Simulation.PlayersNow == nil {
		t.Fatalf("simulation.playersNow = %v, want 47", doc.Simulation)
	}
	if *doc.Simulation.PlayersNow != 47 {
		t.Errorf("simulation.playersNow = %d, want 47", *doc.Simulation.PlayersNow)
	}
}

func TestSimulationPlayersNowIsNullWithoutAFreshSample(t *testing.T) {
	r := mustRange(t, "7d")
	f := populatedProm(r)
	delete(f.instant, BuildQueries(testJob, r).SimPlayersNow)
	doc := mustBuildWith(t, f, r)
	if doc.Simulation == nil {
		t.Fatal("simulation = nil, want an object because the range has samples")
	}
	if doc.Simulation.PlayersNow != nil {
		t.Errorf("simulation.playersNow = %d, want null without a sample of the last five minutes", *doc.Simulation.PlayersNow)
	}
	if doc.Simulation.PlayersPeak != 98 {
		t.Errorf("simulation.playersPeak = %d, want 98 although playersNow is null", doc.Simulation.PlayersPeak)
	}
}

func TestSimulationPointsFollowTheSeriesTimestamps(t *testing.T) {
	for _, name := range []string{"24h", "7d", "30d"} {
		t.Run(name, func(t *testing.T) {
			doc := mustBuildWith(t, populatedProm(mustRange(t, name)), mustRange(t, name))
			if doc.Simulation == nil {
				t.Fatal("simulation = nil, want an object")
			}
			if len(doc.Simulation.Points) != len(doc.Series.Points) {
				t.Fatalf("simulation.points has %d entries, series.points has %d; want the same count",
					len(doc.Simulation.Points), len(doc.Series.Points))
			}
			for i, p := range doc.Simulation.Points {
				if p.T != doc.Series.Points[i].T {
					t.Errorf("simulation.points[%d].t = %q, want %q from series.points", i, p.T, doc.Series.Points[i].T)
				}
			}
		})
	}
}

func TestSimulationPointWithoutSampleIsNull(t *testing.T) {
	doc := mustBuildWith(t, populatedProm(mustRange(t, "24h")), mustRange(t, "24h"))
	p, ok := simPointAt(doc.Simulation.Points, "2026-12-05T11:00:00Z")
	if !ok {
		t.Fatal("no simulation point at 2026-12-05T11:00:00Z")
	}
	if p.Players != nil {
		t.Errorf("simulation.points[11:00].players = %d, want null for a bucket without a sample", *p.Players)
	}
}

func TestSimulationPointCarriesTheSampleOfItsBucket(t *testing.T) {
	doc := mustBuildWith(t, populatedProm(mustRange(t, "24h")), mustRange(t, "24h"))
	// populatedProm answers 52 at 13:00, the end of the bucket that starts at 12:00.
	p, ok := simPointAt(doc.Simulation.Points, "2026-12-05T12:00:00Z")
	if !ok {
		t.Fatal("no simulation point at 2026-12-05T12:00:00Z")
	}
	if p.Players == nil || *p.Players != 52 {
		t.Errorf("simulation.points[12:00].players = %v, want 52", p.Players)
	}
}

func TestSimulationInteractionsHaveSixKeysInFixedOrder(t *testing.T) {
	r := mustRange(t, "7d")
	f := populatedProm(r)
	f.instant[BuildQueries(testJob, r).SimInteractions] = []prom.Sample{
		labelled("kind", "mention", 12),
		labelled("kind", "whisper", 3),
	}
	doc := mustBuildWith(t, f, r)
	want := []Entry{
		{Key: "mention", Count: 12},
		{Key: "whisper", Count: 3},
		{Key: "reply", Count: 0},
		{Key: "plugins", Count: 0},
		{Key: "version", Count: 0},
		{Key: "op_command", Count: 0},
	}
	if !reflect.DeepEqual(doc.Simulation.Interactions, want) {
		t.Errorf("simulation.interactions = %+v, want %+v", doc.Simulation.Interactions, want)
	}
}

func TestSimulationInteractionCountsRoundToIntegers(t *testing.T) {
	r := mustRange(t, "7d")
	f := populatedProm(r)
	f.instant[BuildQueries(testJob, r).SimInteractions] = []prom.Sample{labelled("kind", "reply", 2.6)}
	doc := mustBuildWith(t, f, r)
	if got := doc.Simulation.Interactions[2]; got != (Entry{Key: "reply", Count: 3}) {
		t.Errorf("simulation.interactions[reply] = %+v, want count 3 for 2.6", got)
	}
}

func TestSimulationIgnoresUnknownInteractionKinds(t *testing.T) {
	r := mustRange(t, "7d")
	f := populatedProm(r)
	f.instant[BuildQueries(testJob, r).SimInteractions] = []prom.Sample{labelled("kind", "other", 4)}
	doc := mustBuildWith(t, f, r)
	if len(doc.Simulation.Interactions) != 6 {
		t.Fatalf("simulation.interactions has %d entries, want 6", len(doc.Simulation.Interactions))
	}
	for _, e := range doc.Simulation.Interactions {
		if e.Key == "other" {
			t.Errorf("simulation.interactions contains the unknown kind %q", e.Key)
		}
	}
}

func TestSimulationQueriesEvaluateAtTheClockNow(t *testing.T) {
	now := time.Date(2026, time.December, 9, 18, 0, 0, 0, time.UTC)
	r := mustRange(t, "24h")
	f := populatedProm(r)
	svc := newTestService(f, &fakeUnique{}, now)
	doc := mustBuild(t, svc, r)

	if len(doc.Simulation.Points) != 25 {
		t.Fatalf("simulation.points has %d entries, want 25 for 24h", len(doc.Simulation.Points))
	}
	if first := doc.Simulation.Points[0].T; first != "2026-12-08T18:00:00Z" {
		t.Errorf("simulation.points[0].t = %q, want 2026-12-08T18:00:00Z", first)
	}
	if last := doc.Simulation.Points[24].T; last != "2026-12-09T18:00:00Z" {
		t.Errorf("simulation.points[24].t = %q, want 2026-12-09T18:00:00Z", last)
	}
	for _, c := range f.instantCalls {
		if c.query == BuildQueries(testJob, r).SimPeak && !c.at.Equal(now) {
			t.Errorf("simulation peak evaluated at %s, want %s", c.at, now)
		}
	}
}

func TestFailedSimulationQueryFailsBuild(t *testing.T) {
	r := mustRange(t, "7d")
	q := BuildQueries(testJob, r)
	cases := map[string]string{
		"playersPeak":  q.SimPeak,
		"playersNow":   q.SimPlayersNow,
		"points":       q.SimSeries,
		"interactions": q.SimInteractions,
	}
	for figure, query := range cases {
		t.Run(figure, func(t *testing.T) {
			boom := errors.New("mimir unavailable")
			f := populatedProm(r)
			f.errs[query] = boom

			doc, err := newTestService(f, &fakeUnique{}, testNow()).Build(context.Background(), r)
			if !errors.Is(err, boom) {
				t.Fatalf("Build() error = %v, want it to wrap %v", err, boom)
			}
			if !reflect.ValueOf(doc).IsZero() {
				t.Errorf("Build() returned a partial document on error: %+v", doc)
			}
		})
	}
}

func TestSimulationSeriesIgnoresNaNSamples(t *testing.T) {
	r := mustRange(t, "24h")
	f := populatedProm(r)
	f.series[BuildQueries(testJob, r).SimSeries] = seriesAt(utcAt(time.December, 5, 13, 0), math.NaN())
	doc := mustBuildWith(t, f, r)
	p, _ := simPointAt(doc.Simulation.Points, "2026-12-05T12:00:00Z")
	if p.Players != nil {
		t.Errorf("simulation.points[12:00].players = %d, want null for a NaN sample", *p.Players)
	}
}
