package stats

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/prom"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// Querier is the part of the Prometheus client that the statistics need.
type Querier interface {
	// Instant evaluates query at the instant at.
	Instant(ctx context.Context, query string, at time.Time) ([]prom.Sample, error)
	// Range evaluates query over [start, end] with the given step.
	Range(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]prom.Series, error)
}

// UniqueSourcer counts the distinct source addresses with a handshake at or after since. The
// store of Strix satisfies it.
type UniqueSourcer interface {
	UniqueSources(ctx context.Context, since time.Time) (int64, error)
}

// Service builds statistics documents from Mimir and the store.
type Service struct {
	// Prom answers the PromQL queries of design.md, decision 2.
	Prom Querier
	// Unique counts the unique sources of design.md, decision 4.
	Unique UniqueSourcer
	// Job is the value of the job label in every selector.
	Job string
	// Clock is the time source. Tests inject a fake one.
	Clock clock.Clock
	// Traffic reads the traffic sums and the rate-limited sources. Nil leaves both at their empty
	// values: null totals and zero sources.
	Traffic TrafficSource
	// RateLimitEnabled is true when the firewall integration runs. When false, the sources are not
	// counted and read as zero.
	RateLimitEnabled bool
	// LinkCapacityBPS is the configured capacity of the honeypot link, reported as it is.
	LinkCapacityBPS int64
}

// TrafficSource is the store side of the traffic and rate-limit figures. store.Store satisfies it.
type TrafficSource interface {
	TrafficSince(ctx context.Context, since time.Time) (store.Traffic, error)
	RateLimitedSources(ctx context.Context, now time.Time) (int64, error)
}

// topListLimit is the most entries of one top list.
const topListLimit = 10

// interactionKinds are the kinds of simulation.interactions, in the order of the response. Samples of
// other kinds are left out.
var interactionKinds = []string{"mention", "whisper", "reply", "plugins", "version", "op_command"}

// unknownCountry is the country label value that topCountries never shows.
const unknownCountry = "unknown"

// Build computes the statistics document of range r. It fails when any Prometheus query fails, and
// then returns no partial document. A failed unique-source count is not an error: the field is nil.
func (s *Service) Build(ctx context.Context, r RangeSpec) (Document, error) {
	now := s.Clock.Now().UTC()
	q := BuildQueries(s.Job, r)

	var doc Document
	doc.GeneratedAt = now.Format(time.RFC3339)
	doc.Range = r.Name

	totals := []struct {
		figure, query string
		dst           *int64
	}{
		{"totals.handshakes", q.Handshakes, &doc.Totals.Handshakes},
		{"totals.statusPings", q.StatusPings, &doc.Totals.StatusPings},
		{"totals.loginAttempts", q.LoginAttempts, &doc.Totals.LoginAttempts},
		{"totals.commands", q.Commands, &doc.Totals.Commands},
		{"totals.chatMessages", q.ChatMessages, &doc.Totals.ChatMessages},
		{"totals.payloads", q.Payloads, &doc.Totals.Payloads},
	}
	for _, t := range totals {
		v, err := s.total(ctx, t.figure, t.query, now)
		if err != nil {
			return Document{}, err
		}
		*t.dst = v
	}

	var err error
	if doc.TopCountries, err = s.topList(ctx, "topCountries", q.TopCountries, "country", unknownCountry, now); err != nil {
		return Document{}, err
	}
	if doc.TopClientBrands, err = s.topList(ctx, "topClientBrands", q.TopClientBrands, "brand", "", now); err != nil {
		return Document{}, err
	}
	if doc.TopCommands, err = s.topList(ctx, "topCommands", q.TopCommands, "command", "", now); err != nil {
		return Document{}, err
	}
	if doc.ProtocolVersions, err = s.topList(ctx, "protocolVersions", q.ProtocolVersions, "protocol_version", "", now); err != nil {
		return Document{}, err
	}
	if doc.PayloadKinds, err = s.topList(ctx, "payloadKinds", q.PayloadKinds, "kind", "", now); err != nil {
		return Document{}, err
	}

	if doc.Series, err = s.series(ctx, q, r, now); err != nil {
		return Document{}, err
	}

	// The simulation is part of the document: a failed query fails the build, as the series does.
	if doc.Simulation, err = s.simulation(ctx, q, r, now); err != nil {
		return Document{}, err
	}

	// The unique-source count comes from the store. Its failure leaves the field null and the
	// document is still served.
	if n, err := s.Unique.UniqueSources(ctx, now.Add(-r.Window)); err == nil {
		doc.Totals.UniqueSources = &n
	}

	doc.TrafficBasis = trafficBasis
	doc.LinkCapacityBitsPerSecond = s.LinkCapacityBPS
	if s.Traffic != nil {
		tr, err := s.Traffic.TrafficSince(ctx, now.Add(-r.Window))
		if err != nil {
			return Document{}, err
		}
		doc.Totals.BytesIn, doc.Totals.BytesOut = tr.BytesIn, tr.BytesOut
		if s.RateLimitEnabled {
			n, err := s.Traffic.RateLimitedSources(ctx, now)
			if err != nil {
				return Document{}, err
			}
			doc.RateLimitedSources = n
		}
	}
	doc.PeakBitsPerSecond = s.peak(ctx, r, now)
	return doc, nil
}

// peak returns the peak bit rate of the range from Mimir, or nil when Mimir fails or has no sample.
// A failure never fails the document: the peak is shown as not measured.
func (s *Service) peak(ctx context.Context, r RangeSpec, now time.Time) *int64 {
	samples, err := s.Prom.Instant(ctx, peakQuery(r.Name), now)
	if err != nil || len(samples) == 0 {
		return nil
	}
	v := samples[0].Value
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	n := int64(math.Round(v))
	return &n
}

// total evaluates one instant query that yields the total of a figure.
func (s *Service) total(ctx context.Context, figure, query string, at time.Time) (int64, error) {
	samples, err := s.Prom.Instant(ctx, query, at)
	if err != nil {
		return 0, fmt.Errorf("stats: %s: %w", figure, err)
	}
	return toCount(sumValues(samples)), nil
}

// topList evaluates one topk query and turns it into at most topListLimit entries. Samples without
// the label, and samples whose key is drop, are left out.
func (s *Service) topList(ctx context.Context, figure, query, label, drop string, at time.Time) ([]Entry, error) {
	samples, err := s.Prom.Instant(ctx, query, at)
	if err != nil {
		return nil, fmt.Errorf("stats: %s: %w", figure, err)
	}
	entries := make([]Entry, 0, len(samples))
	for _, sm := range samples {
		key := sm.Labels[label]
		if key == "" || key == drop {
			continue
		}
		entries = append(entries, Entry{Key: key, Count: toCount(sm.Value)})
	}
	slices.SortFunc(entries, compareEntries)
	if len(entries) > topListLimit {
		entries = entries[:topListLimit]
	}
	return entries, nil
}

// series evaluates the two range queries and merges them into one point per step. A point is
// labelled with the start of its bucket [t, t+step). The last point is the bucket in progress at
// now, so the queries are evaluated one step later, from start+step to end+step: Prometheus reports
// the increase of a bucket at its end, and the value evaluated at t+step belongs to the point t.
func (s *Service) series(ctx context.Context, q Queries, r RangeSpec, now time.Time) (Series, error) {
	end := now.Truncate(r.Step)
	start := end.Add(-r.Window)

	statusPings, err := s.seriesValues(ctx, "series.statusPings", q.SeriesStatusPings, start.Add(r.Step), end.Add(r.Step), r.Step)
	if err != nil {
		return Series{}, err
	}
	logins, err := s.seriesValues(ctx, "series.logins", q.SeriesLogins, start.Add(r.Step), end.Add(r.Step), r.Step)
	if err != nil {
		return Series{}, err
	}

	points := make([]Point, 0, int(r.Window/r.Step)+1)
	for t := start; !t.After(end); t = t.Add(r.Step) {
		key := t.Add(r.Step).Unix()
		points = append(points, Point{
			T:           t.Format(time.RFC3339),
			StatusPings: toCount(statusPings[key]),
			Logins:      toCount(logins[key]),
		})
	}
	return Series{Step: r.StepName, Points: points}, nil
}

// simulation returns the simulated server of the range, or nil when Mimir has no sample of the gauge
// in the range: the simulation is then switched off. A failed query fails the build; it is never
// reported as the simulation being off.
func (s *Service) simulation(ctx context.Context, q Queries, r RangeSpec, now time.Time) (*Simulation, error) {
	peak, err := s.Prom.Instant(ctx, q.SimPeak, now)
	if err != nil {
		return nil, fmt.Errorf("stats: simulation.playersPeak: %w", err)
	}
	if len(peak) == 0 {
		return nil, nil
	}
	sim := &Simulation{PlayersPeak: toCount(peak[0].Value)}

	nowSamples, err := s.Prom.Instant(ctx, q.SimPlayersNow, now)
	if err != nil {
		return nil, fmt.Errorf("stats: simulation.playersNow: %w", err)
	}
	if len(nowSamples) > 0 && !math.IsNaN(nowSamples[0].Value) {
		n := toCount(nowSamples[0].Value)
		sim.PlayersNow = &n
	}

	// The curve has the buckets of series.points and is aligned the same way: the value evaluated at
	// t+step belongs to the bucket that starts at t.
	end := now.Truncate(r.Step)
	start := end.Add(-r.Window)
	values, err := s.simulationSeries(ctx, q.SimSeries, start.Add(r.Step), end.Add(r.Step), r.Step)
	if err != nil {
		return nil, err
	}
	sim.Points = make([]SimPoint, 0, int(r.Window/r.Step)+1)
	for t := start; !t.After(end); t = t.Add(r.Step) {
		p := SimPoint{T: t.Format(time.RFC3339)}
		if v, ok := values[t.Add(r.Step).Unix()]; ok {
			n := toCount(v)
			p.Players = &n
		}
		sim.Points = append(sim.Points, p)
	}

	interactions, err := s.Prom.Instant(ctx, q.SimInteractions, now)
	if err != nil {
		return nil, fmt.Errorf("stats: simulation.interactions: %w", err)
	}
	counts := make(map[string]int64, len(interactions))
	for _, sm := range interactions {
		counts[sm.Labels["kind"]] = toCount(sm.Value)
	}
	sim.Interactions = make([]Entry, 0, len(interactionKinds))
	for _, kind := range interactionKinds {
		sim.Interactions = append(sim.Interactions, Entry{Key: kind, Count: counts[kind]})
	}
	return sim, nil
}

// simulationSeries evaluates the range query of the simulated curve and returns the largest value
// per Unix second. NaN values are left out, so that a bucket without a sample is absent.
func (s *Service) simulationSeries(ctx context.Context, query string, start, end time.Time, step time.Duration) (map[int64]float64, error) {
	all, err := s.Prom.Range(ctx, query, start, end, step)
	if err != nil {
		return nil, fmt.Errorf("stats: simulation.points: %w", err)
	}
	values := make(map[int64]float64)
	for _, series := range all {
		for _, p := range series.Points {
			if math.IsNaN(p.V) {
				continue
			}
			key := p.T.Unix()
			if old, ok := values[key]; !ok || p.V > old {
				values[key] = p.V
			}
		}
	}
	return values, nil
}

// seriesValues evaluates one range query and returns its values by Unix second. Values of series
// that share a timestamp are added up, and NaN values are left out.
func (s *Service) seriesValues(ctx context.Context, figure, query string, start, end time.Time, step time.Duration) (map[int64]float64, error) {
	all, err := s.Prom.Range(ctx, query, start, end, step)
	if err != nil {
		return nil, fmt.Errorf("stats: %s: %w", figure, err)
	}
	values := make(map[int64]float64)
	for _, series := range all {
		for _, p := range series.Points {
			if !math.IsNaN(p.V) {
				values[p.T.Unix()] += p.V
			}
		}
	}
	return values, nil
}

// sumValues adds up the values of the samples, leaving out NaN values. No samples give zero.
func sumValues(samples []prom.Sample) float64 {
	var sum float64
	for _, sm := range samples {
		if !math.IsNaN(sm.Value) {
			sum += sm.Value
		}
	}
	return sum
}

// toCount turns a backend value into a count. NaN, zero and negative values count as zero; other
// values are rounded to the nearest integer and clamped to the int64 range.
func toCount(v float64) int64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	r := math.Round(v)
	if r >= math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(r)
}

// compareEntries orders entries by count, largest first, and then by key, ascending.
func compareEntries(a, b Entry) int {
	if c := cmp.Compare(b.Count, a.Count); c != 0 {
		return c
	}
	return strings.Compare(a.Key, b.Key)
}
