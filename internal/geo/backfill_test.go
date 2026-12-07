package geo

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// builtNew is the build time of the fake database of the backfill tests.
var builtNew = time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

// fakeBot is one bot of the fake store: the coordinates it holds and the build they came from.
type fakeBot struct {
	coords *store.Coordinates
	built  *time.Time
}

// fakeCoordsStore keeps bots in memory and applies the coordinate rule of the store: an update
// applies only where the stored build is unset or older than the update's build.
type fakeCoordsStore struct {
	bots     map[netip.Addr]*fakeBot
	err      error
	setCalls int
}

var _ CoordsStore = (*fakeCoordsStore)(nil)

func (f *fakeCoordsStore) BackfillCandidates(_ context.Context, built time.Time, limit int) ([]netip.Addr, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []netip.Addr
	for ip, b := range f.bots {
		if b.built == nil || b.built.Before(built) {
			out = append(out, ip)
		}
	}
	slices.SortFunc(out, func(a, b netip.Addr) int { return a.Compare(b) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeCoordsStore) SetCoordinates(_ context.Context, updates []store.CoordsUpdate) (int, error) {
	f.setCalls++
	if f.err != nil {
		return 0, f.err
	}
	n := 0
	for _, u := range updates {
		b, ok := f.bots[u.IP]
		if !ok {
			continue
		}
		if b.built == nil || b.built.Before(u.BuiltAt) {
			b.coords = u.Coords
			built := u.BuiltAt
			b.built = &built
			n++
		}
	}
	return n, nil
}

// fakeLocator answers from a fixed table and reports one build time.
type fakeLocator struct {
	entries map[netip.Addr]store.Coordinates
	built   time.Time
}

func (l *fakeLocator) Lookup(addr netip.Addr) (float64, float64, bool) {
	c, ok := l.entries[addr]
	return c.Lat, c.Lon, ok
}

func (l *fakeLocator) BuildTime() time.Time { return l.built }

// fakeLeader grants or refuses the ingestion lock.
type fakeLeader struct{ held bool }

func (l fakeLeader) Acquire(context.Context) (bool, error) { return l.held, nil }

// unsetBots returns n bots that have no coordinates yet, at 10.0.x.y addresses.
func unsetBots(n int) map[netip.Addr]*fakeBot {
	bots := make(map[netip.Addr]*fakeBot, n)
	for i := range n {
		ip := netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)})
		bots[ip] = &fakeBot{}
	}
	return bots
}

func newBackfill(st *fakeCoordsStore, loc Locator, held bool, batch int) *Backfill {
	return &Backfill{Store: st, Locator: loc, Leader: fakeLeader{held: held}, Batch: batch, Logger: slog.New(slog.DiscardHandler)}
}

func TestBackfillCycleUpdatesAtMostOneBatch(t *testing.T) {
	st := &fakeCoordsStore{bots: unsetBots(1200)}
	loc := &fakeLocator{built: builtNew}

	n, err := newBackfill(st, loc, true, 500).Cycle(t.Context())
	if err != nil {
		t.Fatalf("Cycle returned error: %v", err)
	}
	if n != 500 {
		t.Fatalf("Cycle updated %d bots, want 500", n)
	}
}

func TestBackfillNextCycleContinuesWithTheNextBots(t *testing.T) {
	st := &fakeCoordsStore{bots: unsetBots(1200)}
	loc := &fakeLocator{built: builtNew}
	bf := newBackfill(st, loc, true, 500)

	for range 2 {
		if _, err := bf.Cycle(t.Context()); err != nil {
			t.Fatalf("Cycle returned error: %v", err)
		}
	}
	left := 0
	for _, b := range st.bots {
		if b.built == nil {
			left++
		}
	}
	if left != 200 {
		t.Fatalf("after two cycles %d bots have no coordinates, want 200", left)
	}
}

func TestBackfillWithoutLeaderUpdatesNothing(t *testing.T) {
	st := &fakeCoordsStore{bots: unsetBots(10)}
	loc := &fakeLocator{built: builtNew}

	n, err := newBackfill(st, loc, false, 500).Cycle(t.Context())
	if err != nil {
		t.Fatalf("Cycle returned error: %v", err)
	}
	if n != 0 || st.setCalls != 0 {
		t.Fatalf("without the leader lock Cycle updated %d bots and made %d writes, want none", n, st.setCalls)
	}
}

func TestBackfillStoresNullCoordinatesForAddressWithoutEntry(t *testing.T) {
	st := &fakeCoordsStore{bots: unsetBots(1)}
	ip := netip.MustParseAddr("10.0.0.0")
	loc := &fakeLocator{built: builtNew} // no entries: every address lacks one

	if _, err := newBackfill(st, loc, true, 500).Cycle(t.Context()); err != nil {
		t.Fatalf("Cycle returned error: %v", err)
	}
	b := st.bots[ip]
	if b.coords != nil {
		t.Fatalf("coords = %+v, want nil for an address without an entry", *b.coords)
	}
	if b.built == nil || !b.built.Equal(builtNew) {
		t.Fatalf("built = %v, want the database build %v", b.built, builtNew)
	}
}

func TestBackfillSecondRunWithSameBuildSelectsNothing(t *testing.T) {
	st := &fakeCoordsStore{bots: unsetBots(3)}
	loc := &fakeLocator{built: builtNew}
	bf := newBackfill(st, loc, true, 500)

	if _, err := bf.Cycle(t.Context()); err != nil {
		t.Fatalf("first Cycle returned error: %v", err)
	}
	st.setCalls = 0
	n, err := bf.Cycle(t.Context())
	if err != nil {
		t.Fatalf("second Cycle returned error: %v", err)
	}
	if n != 0 || st.setCalls != 0 {
		t.Fatalf("second Cycle updated %d bots and made %d writes, want none", n, st.setCalls)
	}
}

func TestBackfillStoreErrorIsReturnedAndLogsNoCoordinates(t *testing.T) {
	st := &fakeCoordsStore{bots: unsetBots(1), err: errors.New("write failed")}
	ip := netip.MustParseAddr("10.0.0.0")
	loc := &fakeLocator{
		entries: map[netip.Addr]store.Coordinates{ip: {Lat: 60.2, Lon: 24.9}},
		built:   builtNew,
	}
	var logs bytes.Buffer
	bf := newBackfill(st, loc, true, 500)
	bf.Logger = slog.New(slog.NewTextHandler(&logs, nil))

	_, err := bf.Cycle(t.Context())
	if err == nil {
		t.Fatal("Cycle returned no error for a failing store")
	}
	for _, secret := range []string{"60.2", "24.9"} {
		if strings.Contains(logs.String(), secret) || strings.Contains(err.Error(), secret) {
			t.Fatalf("coordinate %s appears in logs or error", secret)
		}
	}
}

func TestBackfillFindsNoBotsWhenNoneIsSelectable(t *testing.T) {
	st := &fakeCoordsStore{bots: map[netip.Addr]*fakeBot{}}
	n, err := newBackfill(st, &fakeLocator{built: builtNew}, true, 500).Cycle(t.Context())
	if err != nil || n != 0 {
		t.Fatalf("Cycle = (%d, %v), want (0, nil)", n, err)
	}
	if st.setCalls != 0 {
		t.Fatalf("SetCoordinates called %d times for an empty selection, want 0", st.setCalls)
	}
}
