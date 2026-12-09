package stats

import (
	"context"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/prom"
)

// testJob is the job name of every test. The golden queries in queries_test.go use it too.
const testJob = "lanius"

// testNow is the injected present of the tests. It is an odd time, so that the alignment of the
// series is visible.
func testNow() time.Time {
	return time.Date(2026, time.December, 5, 13, 47, 23, 0, time.UTC)
}

// utcAt returns a UTC time in 2026 for the test tables.
func utcAt(month time.Month, day, hour, minute int) time.Time {
	return time.Date(2026, month, day, hour, minute, 0, 0, time.UTC)
}

// fakeProm is a Querier that answers from canned results keyed by query text. A query without a
// canned result returns no data. Every call is recorded, so that a test can assert what was issued.
type fakeProm struct {
	instant      map[string][]prom.Sample
	series       map[string][]prom.Series
	errs         map[string]error
	instantCalls []instantCall
	rangeCalls   []rangeCall
}

type instantCall struct {
	query string
	at    time.Time
}

type rangeCall struct {
	query      string
	start, end time.Time
	step       time.Duration
}

func newFakeProm() *fakeProm {
	return &fakeProm{
		instant: make(map[string][]prom.Sample),
		series:  make(map[string][]prom.Series),
		errs:    make(map[string]error),
	}
}

// Instant implements Querier.
func (f *fakeProm) Instant(_ context.Context, query string, at time.Time) ([]prom.Sample, error) {
	f.instantCalls = append(f.instantCalls, instantCall{query: query, at: at})
	if err := f.errs[query]; err != nil {
		return nil, err
	}
	return f.instant[query], nil
}

// Range implements Querier.
func (f *fakeProm) Range(_ context.Context, query string, start, end time.Time, step time.Duration) ([]prom.Series, error) {
	f.rangeCalls = append(f.rangeCalls, rangeCall{query: query, start: start, end: end, step: step})
	if err := f.errs[query]; err != nil {
		return nil, err
	}
	return f.series[query], nil
}

// fakeUnique is a UniqueSourcer with a fixed answer. It records the start of every request.
type fakeUnique struct {
	count int64
	err   error
	since []time.Time
}

// UniqueSources implements UniqueSourcer.
func (f *fakeUnique) UniqueSources(_ context.Context, since time.Time) (int64, error) {
	f.since = append(f.since, since)
	return f.count, f.err
}

// newTestService wires a service to the fakes and to a fake clock set to now.
func newTestService(p Querier, u UniqueSourcer, now time.Time) *Service {
	return &Service{Prom: p, Unique: u, Job: testJob, Clock: clock.NewFake(now)}
}

// mustRange parses a range name of the contract and fails the test when it is not supported.
func mustRange(t *testing.T, name string) RangeSpec {
	t.Helper()
	r, ok := ParseRange(name)
	if !ok {
		t.Fatalf("ParseRange(%q) ok = false, want true", name)
	}
	return r
}

// mustBuild builds a document and fails the test on error.
func mustBuild(t *testing.T, svc *Service, r RangeSpec) Document {
	t.Helper()
	doc, err := svc.Build(context.Background(), r)
	if err != nil {
		t.Fatalf("Build(%s) error = %v, want nil", r.Name, err)
	}
	return doc
}

// mustBuildWith builds a document from a Prometheus fake and a unique-sources fake that returns 0.
func mustBuildWith(t *testing.T, p *fakeProm, r RangeSpec) Document {
	t.Helper()
	return mustBuild(t, newTestService(p, &fakeUnique{}, testNow()), r)
}

// labelled returns a Prometheus sample with one label.
func labelled(label, key string, v float64) prom.Sample {
	return prom.Sample{Labels: map[string]string{label: key}, Value: v}
}

// populatedProm answers every query of range r with one result. Each total has a distinct value, so
// that a test can see which query fed which field.
func populatedProm(r RangeSpec) *fakeProm {
	q := BuildQueries(testJob, r)
	f := newFakeProm()
	f.instant[q.Handshakes] = []prom.Sample{{Value: 100}}
	f.instant[q.StatusPings] = []prom.Sample{{Value: 70}}
	f.instant[q.LoginAttempts] = []prom.Sample{{Value: 5}}
	f.instant[q.Commands] = []prom.Sample{{Value: 9}}
	f.instant[q.ChatMessages] = []prom.Sample{{Value: 3}}
	f.instant[q.Payloads] = []prom.Sample{{Value: 2}}
	f.instant[q.TopCountries] = []prom.Sample{labelled("country", "DE", 60), labelled("country", "US", 40)}
	f.instant[q.TopClientBrands] = []prom.Sample{labelled("brand", "vanilla", 30)}
	f.instant[q.TopCommands] = []prom.Sample{labelled("command", "op", 12)}
	f.instant[q.ProtocolVersions] = []prom.Sample{labelled("protocol_version", "774", 80)}
	f.instant[q.PayloadKinds] = []prom.Sample{labelled("kind", "jndi", 2)}
	f.series[q.SeriesStatusPings] = []prom.Series{{Points: []prom.Point{{T: utcAt(time.December, 5, 12, 0), V: 4}}}}
	f.series[q.SeriesLogins] = []prom.Series{{Points: []prom.Point{{T: utcAt(time.December, 5, 12, 0), V: 1}}}}
	f.instant[q.SimPeak] = []prom.Sample{{Value: 98}}
	f.instant[q.SimPlayersNow] = []prom.Sample{{Value: 47}}
	f.series[q.SimSeries] = []prom.Series{{Points: []prom.Point{{T: utcAt(time.December, 5, 13, 0), V: 52}}}}
	f.instant[q.SimInteractions] = []prom.Sample{labelled("kind", "mention", 12)}
	return f
}
