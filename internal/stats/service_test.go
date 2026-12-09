package stats

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/prom"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// The production types must satisfy the interfaces that the service depends on.
var (
	_ Querier       = (*prom.Client)(nil)
	_ UniqueSourcer = store.Store(nil)
)

func TestBuildIssuesExactlyTheDesignQueries(t *testing.T) {
	r := mustRange(t, "7d")
	f := newFakeProm()
	mustBuildWith(t, f, r)

	q := BuildQueries(testJob, r)
	// Without a simulation sample the other simulation queries are not sent: the peak alone decides.
	wantInstant := []string{q.Handshakes, q.StatusPings, q.LoginAttempts, q.Commands, q.ChatMessages, q.Payloads,
		q.TopCountries, q.TopClientBrands, q.TopCommands, q.ProtocolVersions, q.PayloadKinds, peakQuery("7d"), q.SimPeak}
	gotInstant := make([]string, 0, len(f.instantCalls))
	for _, c := range f.instantCalls {
		gotInstant = append(gotInstant, c.query)
		if !c.at.Equal(testNow()) {
			t.Errorf("instant query %q evaluated at %s, want %s", c.query, c.at, testNow())
		}
	}
	if !sameQueries(gotInstant, wantInstant) {
		t.Errorf("instant queries = %q, want %q", gotInstant, wantInstant)
	}

	wantRange := []string{q.SeriesStatusPings, q.SeriesLogins}
	gotRange := make([]string, 0, len(f.rangeCalls))
	for _, c := range f.rangeCalls {
		gotRange = append(gotRange, c.query)
	}
	if !sameQueries(gotRange, wantRange) {
		t.Errorf("range queries = %q, want %q", gotRange, wantRange)
	}
}

func TestBuildReportsTheRequestedRange(t *testing.T) {
	doc := mustBuildWith(t, newFakeProm(), mustRange(t, "30d"))
	if doc.Range != "30d" {
		t.Errorf("Range = %q, want %q", doc.Range, "30d")
	}
}

func TestGeneratedAtIsUTCToTheSecond(t *testing.T) {
	cet := time.FixedZone("CET", 60*60)
	now := time.Date(2026, time.December, 5, 13, 47, 23, 987654321, cet)
	svc := newTestService(newFakeProm(), &fakeUnique{}, now)
	doc := mustBuild(t, svc, mustRange(t, "7d"))
	if want := "2026-12-05T12:47:23Z"; doc.GeneratedAt != want {
		t.Errorf("GeneratedAt = %q, want %q", doc.GeneratedAt, want)
	}
}

func TestTotalsTakeEachFigureFromItsOwnQuery(t *testing.T) {
	doc := mustBuildWith(t, populatedProm(mustRange(t, "7d")), mustRange(t, "7d"))
	checks := []struct {
		name      string
		got, want int64
	}{
		{"handshakes", doc.Totals.Handshakes, 100},
		{"statusPings", doc.Totals.StatusPings, 70},
		{"loginAttempts", doc.Totals.LoginAttempts, 5},
		{"commands", doc.Totals.Commands, 9},
		{"chatMessages", doc.Totals.ChatMessages, 3},
		{"payloads", doc.Totals.Payloads, 2},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("totals.%s = %d, want %d", c.name, c.got, c.want)
		}
	}
}

func TestTotalsAreRoundedToIntegers(t *testing.T) {
	r := mustRange(t, "7d")
	q := BuildQueries(testJob, r)
	f := newFakeProm()
	f.instant[q.Handshakes] = []prom.Sample{{Value: 41.6}}
	f.instant[q.Commands] = []prom.Sample{{Value: 7.4}}
	doc := mustBuildWith(t, f, r)
	if doc.Totals.Handshakes != 42 {
		t.Errorf("totals.handshakes = %d, want 42 (41.6 rounded)", doc.Totals.Handshakes)
	}
	if doc.Totals.Commands != 7 {
		t.Errorf("totals.commands = %d, want 7 (7.4 rounded)", doc.Totals.Commands)
	}
}

func TestNaNTotalCountsAsZero(t *testing.T) {
	r := mustRange(t, "7d")
	f := newFakeProm()
	f.instant[BuildQueries(testJob, r).Handshakes] = []prom.Sample{{Value: math.NaN()}}
	doc := mustBuildWith(t, f, r)
	if doc.Totals.Handshakes != 0 {
		t.Errorf("totals.handshakes = %d, want 0 for a NaN sample", doc.Totals.Handshakes)
	}
}

func TestNegativeTotalClampsToZero(t *testing.T) {
	r := mustRange(t, "7d")
	f := newFakeProm()
	f.instant[BuildQueries(testJob, r).Payloads] = []prom.Sample{{Value: -3}}
	doc := mustBuildWith(t, f, r)
	if doc.Totals.Payloads != 0 {
		t.Errorf("totals.payloads = %d, want 0 for a negative sample", doc.Totals.Payloads)
	}
}

func TestMissingTotalCountsAsZero(t *testing.T) {
	doc := mustBuildWith(t, newFakeProm(), mustRange(t, "7d"))
	if doc.Totals.ChatMessages != 0 {
		t.Errorf("totals.chatMessages = %d, want 0 when Prometheus returns no sample", doc.Totals.ChatMessages)
	}
}

func TestTopCountriesHoldAtMostTenEntries(t *testing.T) {
	r := mustRange(t, "7d")
	f := newFakeProm()
	var samples []prom.Sample
	for i := 1; i <= 12; i++ {
		samples = append(samples, labelled("country", fmt.Sprintf("C%02d", i), float64(i)))
	}
	f.instant[BuildQueries(testJob, r).TopCountries] = samples
	doc := mustBuildWith(t, f, r)

	want := []string{"C12", "C11", "C10", "C09", "C08", "C07", "C06", "C05", "C04", "C03"}
	if got := keysOf(doc.TopCountries); !slices.Equal(got, want) {
		t.Errorf("topCountries keys = %q, want the ten largest in descending order %q", got, want)
	}
}

func TestTopListsSortByCountDescendingThenKeyAscending(t *testing.T) {
	r := mustRange(t, "7d")
	f := newFakeProm()
	f.instant[BuildQueries(testJob, r).TopCommands] = []prom.Sample{
		labelled("command", "op", 5),
		labelled("command", "ban", 5),
		labelled("command", "tp", 9),
		labelled("command", "kick", 1),
	}
	doc := mustBuildWith(t, f, r)

	want := []string{"tp", "ban", "op", "kick"}
	if got := keysOf(doc.TopCommands); !slices.Equal(got, want) {
		t.Errorf("topCommands keys = %q, want %q", got, want)
	}
}

func TestTopCountriesNeverContainUnknown(t *testing.T) {
	r := mustRange(t, "7d")
	f := newFakeProm()
	f.instant[BuildQueries(testJob, r).TopCountries] = []prom.Sample{
		labelled("country", "unknown", 50),
		labelled("country", "DE", 3),
		labelled("country", "US", 2),
	}
	doc := mustBuildWith(t, f, r)

	want := []string{"DE", "US"}
	if got := keysOf(doc.TopCountries); !slices.Equal(got, want) {
		t.Errorf("topCountries keys = %q, want %q", got, want)
	}
}

func TestTopListSkipsSamplesWithoutTheKeyLabel(t *testing.T) {
	r := mustRange(t, "7d")
	f := newFakeProm()
	f.instant[BuildQueries(testJob, r).TopCommands] = []prom.Sample{
		{Labels: map[string]string{}, Value: 4},
		labelled("command", "op", 2),
	}
	doc := mustBuildWith(t, f, r)

	want := []string{"op"}
	if got := keysOf(doc.TopCommands); !slices.Equal(got, want) {
		t.Errorf("topCommands keys = %q, want %q", got, want)
	}
}

func TestTopListCountsRoundToIntegers(t *testing.T) {
	r := mustRange(t, "7d")
	f := newFakeProm()
	f.instant[BuildQueries(testJob, r).TopCommands] = []prom.Sample{labelled("command", "op", 2.6)}
	doc := mustBuildWith(t, f, r)

	if len(doc.TopCommands) != 1 || doc.TopCommands[0].Count != 3 {
		t.Errorf("topCommands = %+v, want one entry with count 3 (2.6 rounded)", doc.TopCommands)
	}
}

func TestTopListKeysComeFromTheirQueryLabel(t *testing.T) {
	doc := mustBuildWith(t, populatedProm(mustRange(t, "7d")), mustRange(t, "7d"))
	checks := []struct {
		list      string
		got, want []string
	}{
		{"topCountries", keysOf(doc.TopCountries), []string{"DE", "US"}},
		{"topClientBrands", keysOf(doc.TopClientBrands), []string{"vanilla"}},
		{"topCommands", keysOf(doc.TopCommands), []string{"op"}},
		{"protocolVersions", keysOf(doc.ProtocolVersions), []string{"774"}},
		{"payloadKinds", keysOf(doc.PayloadKinds), []string{"jndi"}},
	}
	for _, c := range checks {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s keys = %q, want %q", c.list, c.got, c.want)
		}
	}
}

func TestSeriesStepFollowsTheRange(t *testing.T) {
	cases := []struct {
		name, step string
	}{
		{"24h", "1h"},
		{"7d", "6h"},
		{"30d", "1d"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := mustBuildWith(t, newFakeProm(), mustRange(t, c.name))
			if doc.Series.Step != c.step {
				t.Errorf("series.step for range %s = %q, want %q", c.name, doc.Series.Step, c.step)
			}
		})
	}
}

func TestSeriesPointsAreMultiplesOfTheStepInUTC(t *testing.T) {
	for _, name := range []string{"24h", "7d", "30d"} {
		t.Run(name, func(t *testing.T) {
			r := mustRange(t, name)
			doc := mustBuildWith(t, newFakeProm(), r)
			stepSeconds := int64(r.Step / time.Second)
			var prev time.Time
			for i, p := range doc.Series.Points {
				if !strings.HasSuffix(p.T, "Z") {
					t.Errorf("point %d t = %q, want a UTC timestamp with suffix Z", i, p.T)
				}
				ts, err := time.Parse(time.RFC3339, p.T)
				if err != nil {
					t.Fatalf("point %d t = %q, not RFC 3339: %v", i, p.T, err)
				}
				if ts.Unix()%stepSeconds != 0 {
					t.Errorf("point %d t = %q, want a multiple of the step %s", i, p.T, r.Step)
				}
				if i > 0 && !ts.After(prev) {
					t.Errorf("point %d t = %q is not after the previous point %s", i, p.T, prev.Format(time.RFC3339))
				}
				prev = ts
			}
		})
	}
}

func TestSevenDaySeriesSpansTheWindowEndingAtTheLastStepBoundary(t *testing.T) {
	doc := mustBuildWith(t, newFakeProm(), mustRange(t, "7d"))
	if n := len(doc.Series.Points); n != 29 {
		t.Fatalf("series has %d points, want 29 (one per six hours from start to end, both included)", n)
	}
	if first := doc.Series.Points[0].T; first != "2026-11-28T12:00:00Z" {
		t.Errorf("first point t = %q, want %q", first, "2026-11-28T12:00:00Z")
	}
	if last := doc.Series.Points[28].T; last != "2026-12-05T12:00:00Z" {
		t.Errorf("last point t = %q, want %q", last, "2026-12-05T12:00:00Z")
	}
}

func TestThirtyDaySeriesEndsAtUTCMidnight(t *testing.T) {
	doc := mustBuildWith(t, newFakeProm(), mustRange(t, "30d"))
	if n := len(doc.Series.Points); n != 31 {
		t.Fatalf("series has %d points, want 31", n)
	}
	if first := doc.Series.Points[0].T; first != "2026-11-05T00:00:00Z" {
		t.Errorf("first point t = %q, want %q", first, "2026-11-05T00:00:00Z")
	}
	if last := doc.Series.Points[30].T; last != "2026-12-05T00:00:00Z" {
		t.Errorf("last point t = %q, want %q", last, "2026-12-05T00:00:00Z")
	}
}

func TestSeriesQueriesUseTheAlignedWindowAndStep(t *testing.T) {
	f := newFakeProm()
	mustBuildWith(t, f, mustRange(t, "7d"))

	// Evaluated one step later than the labels: the point t is the value at t+6h.
	wantStart := utcAt(time.November, 28, 18, 0)
	wantEnd := utcAt(time.December, 5, 18, 0)
	if len(f.rangeCalls) != 2 {
		t.Fatalf("range queries issued = %d, want 2", len(f.rangeCalls))
	}
	for _, c := range f.rangeCalls {
		if !c.start.Equal(wantStart) || !c.end.Equal(wantEnd) || c.step != 6*time.Hour {
			t.Errorf("range query %q: start %s end %s step %s, want start %s end %s step 6h0m0s",
				c.query, c.start, c.end, c.step, wantStart, wantEnd)
		}
	}
}

func TestSeriesLastPointCoversInProgressBucket(t *testing.T) {
	// At 21:30 the step 6h bucket [18:00, 00:00) is still in progress. Prometheus reports its
	// increase at the evaluation time 00:00, which is the end of the bucket, not its start.
	now := utcAt(time.December, 5, 21, 30)
	r := mustRange(t, "7d")
	q := BuildQueries(testJob, r)
	f := newFakeProm()
	f.series[q.SeriesStatusPings] = []prom.Series{{Points: []prom.Point{
		{T: utcAt(time.December, 6, 0, 0), V: 7},
	}}}
	doc := mustBuild(t, newTestService(f, &fakeUnique{}, now), r)

	last := doc.Series.Points[len(doc.Series.Points)-1]
	if want := "2026-12-05T18:00:00Z"; last.T != want {
		t.Fatalf("last point t = %q, want %q", last.T, want)
	}
	if last.StatusPings != 7 {
		t.Errorf("last point statusPings = %d, want 7 from the in-progress bucket", last.StatusPings)
	}

	var statusCall *rangeCall
	for i := range f.rangeCalls {
		if f.rangeCalls[i].query == q.SeriesStatusPings {
			statusCall = &f.rangeCalls[i]
		}
	}
	if statusCall == nil {
		t.Fatal("status pings range query not issued")
	}
	wantStart, wantEnd := utcAt(time.November, 29, 0, 0), utcAt(time.December, 6, 0, 0)
	if !statusCall.start.Equal(wantStart) || !statusCall.end.Equal(wantEnd) {
		t.Errorf("range query evaluated over %s..%s, want %s..%s (window shifted by one step)",
			statusCall.start, statusCall.end, wantStart, wantEnd)
	}
}

func TestSeriesMergesStatusPingsAndLoginsByTimestamp(t *testing.T) {
	r := mustRange(t, "7d")
	q := BuildQueries(testJob, r)
	// The canned points are the evaluation times, one step after the labels they feed.
	f := newFakeProm()
	f.series[q.SeriesStatusPings] = []prom.Series{{Points: []prom.Point{
		{T: utcAt(time.December, 5, 18, 0), V: 4},
		{T: utcAt(time.December, 4, 12, 0), V: 2},
	}}}
	f.series[q.SeriesLogins] = []prom.Series{{Points: []prom.Point{
		{T: utcAt(time.December, 5, 18, 0), V: 1},
		{T: utcAt(time.December, 5, 12, 0), V: 3},
	}}}
	doc := mustBuildWith(t, f, r)

	checks := []struct {
		t                   string
		statusPings, logins int64
	}{
		{"2026-12-05T12:00:00Z", 4, 1},
		{"2026-12-04T06:00:00Z", 2, 0},
		{"2026-12-05T06:00:00Z", 0, 3},
	}
	for _, c := range checks {
		p, ok := pointAt(doc.Series.Points, c.t)
		if !ok {
			t.Errorf("no series point at %s", c.t)
			continue
		}
		if p.StatusPings != c.statusPings || p.Logins != c.logins {
			t.Errorf("point %s = statusPings %d logins %d, want statusPings %d logins %d",
				c.t, p.StatusPings, p.Logins, c.statusPings, c.logins)
		}
	}
}

func TestUniqueSourcesIsAnIntegerFor30d(t *testing.T) {
	doc := mustBuild(t, newTestService(newFakeProm(), &fakeUnique{count: 1234}, testNow()), mustRange(t, "30d"))
	if doc.Totals.UniqueSources == nil {
		t.Fatal("totals.uniqueSources = nil, want 1234")
	}
	if *doc.Totals.UniqueSources != 1234 {
		t.Errorf("totals.uniqueSources = %d, want 1234", *doc.Totals.UniqueSources)
	}
}

func TestUniqueSourcesIsCountedSinceTheWindowStart(t *testing.T) {
	u := &fakeUnique{}
	mustBuild(t, newTestService(newFakeProm(), u, testNow()), mustRange(t, "30d"))
	want := testNow().Add(-720 * time.Hour)
	if len(u.since) != 1 || !u.since[0].Equal(want) {
		t.Errorf("UniqueSources called with since %v, want once with %s", u.since, want)
	}
}

func TestUniqueSourcesIsNullWhenTheStoreFails(t *testing.T) {
	r := mustRange(t, "7d")
	u := &fakeUnique{err: errors.New("store unavailable")}
	doc := mustBuild(t, newTestService(populatedProm(r), u, testNow()), r)
	if doc.Totals.UniqueSources != nil {
		t.Errorf("totals.uniqueSources = %d, want nil when the store fails", *doc.Totals.UniqueSources)
	}
	if doc.Totals.Handshakes != 100 {
		t.Errorf("totals.handshakes = %d, want 100 when only the store fails", doc.Totals.Handshakes)
	}
	if len(doc.TopCountries) != 2 {
		t.Errorf("topCountries has %d entries, want 2 when only the store fails", len(doc.TopCountries))
	}
}

func TestPrometheusInstantFailureFailsBuild(t *testing.T) {
	r := mustRange(t, "7d")
	boom := errors.New("prometheus unavailable")
	f := populatedProm(r)
	f.errs[BuildQueries(testJob, r).TopCommands] = boom

	doc, err := newTestService(f, &fakeUnique{}, testNow()).Build(context.Background(), r)
	if err == nil {
		t.Fatal("Build() error = nil, want an error when a Prometheus query fails")
	}
	if !errors.Is(err, boom) {
		t.Errorf("Build() error = %v, want it to wrap %v", err, boom)
	}
	if !reflect.ValueOf(doc).IsZero() {
		t.Errorf("Build() returned a partial document on error: %+v", doc)
	}
}

func TestPrometheusRangeFailureFailsBuild(t *testing.T) {
	r := mustRange(t, "7d")
	boom := errors.New("prometheus unavailable")
	f := populatedProm(r)
	f.errs[BuildQueries(testJob, r).SeriesLogins] = boom

	doc, err := newTestService(f, &fakeUnique{}, testNow()).Build(context.Background(), r)
	if !errors.Is(err, boom) {
		t.Errorf("Build() error = %v, want it to wrap %v", err, boom)
	}
	if !reflect.ValueOf(doc).IsZero() {
		t.Errorf("Build() returned a partial document on error: %+v", doc)
	}
}

// sameQueries reports whether two lists hold the same queries, regardless of order.
func sameQueries(got, want []string) bool {
	g := slices.Clone(got)
	w := slices.Clone(want)
	slices.Sort(g)
	slices.Sort(w)
	return slices.Equal(g, w)
}

// keysOf returns the keys of a top list in its order.
func keysOf(entries []Entry) []string {
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, e.Key)
	}
	return keys
}

// pointAt returns the series point with timestamp t.
func pointAt(points []Point, t string) (Point, bool) {
	for _, p := range points {
		if p.T == t {
			return p, true
		}
	}
	return Point{}, false
}
