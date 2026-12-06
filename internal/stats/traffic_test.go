package stats

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/prom"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// fakeTraffic is a traffic source that counts its calls and answers with fixed values.
type fakeTraffic struct {
	traffic      store.Traffic
	trafficErr   error
	sources      int64
	sourcesErr   error
	trafficSince []time.Time
	sourcesNow   []time.Time
}

func (f *fakeTraffic) TrafficSince(_ context.Context, since time.Time) (store.Traffic, error) {
	f.trafficSince = append(f.trafficSince, since)
	return f.traffic, f.trafficErr
}

func (f *fakeTraffic) RateLimitedSources(_ context.Context, now time.Time) (int64, error) {
	f.sourcesNow = append(f.sourcesNow, now)
	return f.sources, f.sourcesErr
}

// trafficService returns a service with the fake traffic source and the given rate-limit setting.
func trafficService(p Querier, tr TrafficSource, enabled bool, now time.Time) *Service {
	s := newTestService(p, &fakeUnique{}, now)
	s.Traffic = tr
	s.RateLimitEnabled = enabled
	s.LinkCapacityBPS = 1000000000
	return s
}

func int64Of(v int64) *int64 { return &v }

func TestTotalsCarryTrafficBytesOfTheRange(t *testing.T) {
	tr := &fakeTraffic{traffic: store.Traffic{BytesIn: int64Of(200), BytesOut: nil}}
	s := trafficService(newFakeProm(), tr, true, testNow())

	doc, err := s.Build(context.Background(), mustRange(t, "7d"))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if doc.Totals.BytesIn == nil || *doc.Totals.BytesIn != 200 {
		t.Errorf("totals.bytesIn = %v, want 200", doc.Totals.BytesIn)
	}
	if doc.Totals.BytesOut != nil {
		t.Errorf("totals.bytesOut = %v, want null", *doc.Totals.BytesOut)
	}
	if want := testNow().Add(-7 * 24 * time.Hour); len(tr.trafficSince) != 1 || !tr.trafficSince[0].Equal(want) {
		t.Errorf("TrafficSince called with %v, want the range start %v", tr.trafficSince, want)
	}
}

func TestRateLimitedSourcesIsReadFromTheStoreAtNow(t *testing.T) {
	tr := &fakeTraffic{sources: 2}
	s := trafficService(newFakeProm(), tr, true, testNow())

	doc, err := s.Build(context.Background(), mustRange(t, "24h"))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if doc.RateLimitedSources != 2 {
		t.Errorf("rateLimitedSources = %d, want 2", doc.RateLimitedSources)
	}
	if len(tr.sourcesNow) != 1 || !tr.sourcesNow[0].Equal(testNow()) {
		t.Errorf("RateLimitedSources called at %v, want %v", tr.sourcesNow, testNow())
	}
}

func TestDisabledRateLimitReportsZeroWithoutStoreCall(t *testing.T) {
	tr := &fakeTraffic{sources: 5}
	s := trafficService(newFakeProm(), tr, false, testNow())

	doc, err := s.Build(context.Background(), mustRange(t, "24h"))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if doc.RateLimitedSources != 0 {
		t.Errorf("rateLimitedSources = %d, want 0 when disabled", doc.RateLimitedSources)
	}
	if len(tr.sourcesNow) != 0 {
		t.Errorf("RateLimitedSources was called while disabled")
	}
}

func TestRateLimitedSourcesStoreFailureFailsBuild(t *testing.T) {
	tr := &fakeTraffic{sourcesErr: errors.New("store down")}
	s := trafficService(newFakeProm(), tr, true, testNow())

	if _, err := s.Build(context.Background(), mustRange(t, "24h")); err == nil {
		t.Error("Build succeeded when the store failed to count sources")
	}
}

func TestPeakQueryUsesTheRangeAndTheSpecifiedExpression(t *testing.T) {
	for _, name := range []string{"24h", "7d", "30d"} {
		p := newFakeProm()
		s := trafficService(p, &fakeTraffic{}, false, testNow())
		if _, err := s.Build(context.Background(), mustRange(t, name)); err != nil {
			t.Fatalf("Build(%s): %v", name, err)
		}
		want := "max_over_time(sum(rate(lanius_bytes_total[5m]))[" + name + ":5m]) * 8"
		if !hasInstant(p, want, testNow()) {
			t.Errorf("range %s: no instant query %q at the request time", name, want)
		}
	}
}

func TestPeakIsTheRoundedInstantValueInBitsPerSecond(t *testing.T) {
	p := newFakeProm()
	s := trafficService(p, &fakeTraffic{}, false, testNow())
	p.instant[peakQuery("7d")] = []prom.Sample{{Value: 511999999.6}}

	doc, err := s.Build(context.Background(), mustRange(t, "7d"))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if doc.PeakBitsPerSecond == nil || *doc.PeakBitsPerSecond != 512000000 {
		t.Errorf("peakBitsPerSecond = %v, want 512000000", doc.PeakBitsPerSecond)
	}
}

func TestEmptyPeakResultIsNullNotZero(t *testing.T) {
	s := trafficService(newFakeProm(), &fakeTraffic{}, false, testNow())

	doc, err := s.Build(context.Background(), mustRange(t, "24h"))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if doc.PeakBitsPerSecond != nil {
		t.Errorf("peakBitsPerSecond = %d, want null for no samples", *doc.PeakBitsPerSecond)
	}
}

func TestPeakFailureKeepsTheRestOfTheDocument(t *testing.T) {
	p := newFakeProm()
	p.errs[peakQuery("24h")] = errors.New("mimir down")
	s := trafficService(p, &fakeTraffic{traffic: store.Traffic{BytesIn: int64Of(9)}}, true, testNow())

	doc, err := s.Build(context.Background(), mustRange(t, "24h"))
	if err != nil {
		t.Fatalf("a peak failure must not fail the document: %v", err)
	}
	if doc.PeakBitsPerSecond != nil {
		t.Errorf("peakBitsPerSecond = %d, want null after a failure", *doc.PeakBitsPerSecond)
	}
	if doc.Totals.BytesIn == nil || *doc.Totals.BytesIn != 9 {
		t.Errorf("totals.bytesIn lost with the peak failure: %v", doc.Totals.BytesIn)
	}
}

func TestDocumentCarriesLinkCapacityAndBasisAsContractKeys(t *testing.T) {
	s := trafficService(newFakeProm(), &fakeTraffic{}, false, testNow())

	doc, err := s.Build(context.Background(), mustRange(t, "24h"))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if doc.LinkCapacityBitsPerSecond != 1000000000 {
		t.Errorf("linkCapacityBitsPerSecond = %d, want 1000000000", doc.LinkCapacityBitsPerSecond)
	}
	if doc.TrafficBasis != "payload-estimate" {
		t.Errorf("trafficBasis = %q, want payload-estimate", doc.TrafficBasis)
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"bytesIn"`, `"bytesOut"`, `"rateLimitedSources"`, `"peakBitsPerSecond"`,
		`"linkCapacityBitsPerSecond"`, `"trafficBasis"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("document JSON lacks %s", key)
		}
	}
}

// hasInstant reports whether the fake received the instant query at the given time.
func hasInstant(p *fakeProm, query string, at time.Time) bool {
	for _, c := range p.instantCalls {
		if c.query == query && c.at.Equal(at) {
			return true
		}
	}
	return false
}
