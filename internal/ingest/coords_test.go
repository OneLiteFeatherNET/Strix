package ingest_test

import (
	"net/netip"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/geo"
	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// coordsBuild is the build time of the fake location database of the ingestion tests.
var coordsBuild = time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

// countingLocator answers from a fixed table and counts the lookups of each address.
type countingLocator struct {
	entries map[netip.Addr][2]float64
	lookups map[netip.Addr]int
}

var _ geo.Locator = (*countingLocator)(nil)

func newCountingLocator(entries map[netip.Addr][2]float64) *countingLocator {
	return &countingLocator{entries: entries, lookups: map[netip.Addr]int{}}
}

func (l *countingLocator) Lookup(addr netip.Addr) (float64, float64, bool) {
	l.lookups[addr]++
	c, ok := l.entries[addr]
	return c[0], c[1], ok
}

func (l *countingLocator) BuildTime() time.Time { return coordsBuild }

func TestCycleStoresTheCoordinatesOfANewBotAddress(t *testing.T) {
	st := &recordingStore{Store: storetest.NewMemory()}
	loc := newCountingLocator(map[netip.Addr][2]float64{netip.MustParseAddr(addrA): {60.2, 24.9}})
	lk := pages([]loki.Entry{line(ago(100*time.Second), ingest.EventHandshake, nil)})

	runCycle(t, newIngesterWithGeo(lk, st, loc))

	g := st.batches[0].Geo[netip.MustParseAddr(addrA)]
	if g.Coords == nil || g.Coords.Lat != 60.2 || g.Coords.Lon != 24.9 {
		t.Fatalf("Coords = %+v, want 60.2 and 24.9", g.Coords)
	}
	if g.CoordsBuiltAt == nil || !g.CoordsBuiltAt.Equal(coordsBuild) {
		t.Fatalf("CoordsBuiltAt = %v, want %v", g.CoordsBuiltAt, coordsBuild)
	}
}

func TestCycleStoresNullCoordinatesAndTheBuildTimeForAnAddressWithoutEntry(t *testing.T) {
	st := &recordingStore{Store: storetest.NewMemory()}
	loc := newCountingLocator(nil)
	lk := pages([]loki.Entry{line(ago(100*time.Second), ingest.EventHandshake, nil)})

	runCycle(t, newIngesterWithGeo(lk, st, loc))

	g := st.batches[0].Geo[netip.MustParseAddr(addrA)]
	if g.Coords != nil {
		t.Fatalf("Coords = %+v, want nil for an address without an entry", *g.Coords)
	}
	if g.CoordsBuiltAt == nil || !g.CoordsBuiltAt.Equal(coordsBuild) {
		t.Fatalf("CoordsBuiltAt = %v, want the build time", g.CoordsBuiltAt)
	}
}

func TestCycleLooksUpEachAddressOfAPageOnce(t *testing.T) {
	st := &recordingStore{Store: storetest.NewMemory()}
	loc := newCountingLocator(nil)
	lk := pages([]loki.Entry{
		line(ago(100*time.Second), ingest.EventHandshake, nil),
		line(ago(90*time.Second), ingest.EventChat, map[string]any{ingest.AttrText: "hi"}),
	})

	runCycle(t, newIngesterWithGeo(lk, st, loc))

	if n := loc.lookups[netip.MustParseAddr(addrA)]; n != 1 {
		t.Fatalf("lookups of one address in one page = %d, want 1", n)
	}
}

func TestCycleWithoutLocatorStoresNoCoordinates(t *testing.T) {
	st := &recordingStore{Store: storetest.NewMemory()}
	lk := pages([]loki.Entry{line(ago(100*time.Second), ingest.EventHandshake, nil)})

	runCycle(t, newIngester(lk, st, ingest.Options{}))

	g := st.batches[0].Geo[netip.MustParseAddr(addrA)]
	if g.Coords != nil || g.CoordsBuiltAt != nil {
		t.Fatalf("with the lookup disabled the geo data holds coordinates: %+v", g)
	}
}

// newIngesterWithGeo returns an ingester at the fixed time base with the leader lock held and the
// location lookup set to loc.
func newIngesterWithGeo(lk ingest.LokiQuerier, st *recordingStore, loc geo.Locator) *ingest.Ingester {
	return newIngester(lk, st, ingest.Options{Geo: loc})
}
