package storetest

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// coordsOld and coordsNew are the build times of two location databases; coordsNew is the later one.
var (
	coordsOld = time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	coordsNew = time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
)

// coordsGeo returns the geo data of one address with coordinates from the given build.
func coordsGeo(lat, lon float64, built time.Time) store.Geo {
	b := built
	return store.Geo{Coords: &store.Coordinates{Lat: lat, Lon: lon}, CoordsBuiltAt: &b}
}

// coordsNullGeo returns the geo data of an address without an entry in the given build.
func coordsNullGeo(built time.Time) store.Geo {
	b := built
	return store.Geo{CoordsBuiltAt: &b}
}

// seedCoordsBot writes one session of the address with the geo data g.
func seedCoordsBot(t *testing.T, s store.Store, id int, address string, started time.Time, g store.Geo) {
	t.Helper()
	seedSession(t, s, sessionSeed{
		sessionID: uuidOf(id),
		ip:        netip.MustParseAddr(address),
		stage:     store.StagePing,
		started:   started,
		geo:       g,
	})
}

// coordsOf returns the coordinates of the bot at address as ListBots reports them.
func coordsOf(t *testing.T, s store.Store, address string) *store.Coordinates {
	t.Helper()
	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 100})
	ip := netip.MustParseAddr(address)
	for _, r := range rows {
		if r.IP == ip {
			return r.Coords
		}
	}
	t.Fatalf("bot %s is not listed", address)
	return nil
}

// candidatesOf returns the backfill candidates of build.
func candidatesOf(t *testing.T, s store.Store, built time.Time, limit int) []netip.Addr {
	t.Helper()
	ips, err := s.BackfillCandidates(context.Background(), built, limit)
	if err != nil {
		t.Fatalf("BackfillCandidates: %v", err)
	}
	return ips
}

// mapPointsOf returns the map points since cutoff.
func mapPointsOf(t *testing.T, s store.Store, cutoff time.Time, limit int) []store.MapPoint {
	t.Helper()
	points, err := s.MapPoints(context.Background(), cutoff, limit)
	if err != nil {
		t.Fatalf("MapPoints: %v", err)
	}
	return points
}

func checkCoordsStoredOnFirstSight(t *testing.T, s store.Store) {
	seedCoordsBot(t, s, 1, "203.0.113.1", fixtureNow(), coordsGeo(60.2, 24.9, coordsOld))

	c := coordsOf(t, s, "203.0.113.1")
	if c == nil || c.Lat != 60.2 || c.Lon != 24.9 {
		t.Fatalf("Coords = %+v, want 60.2 and 24.9", c)
	}
}

func checkCoordsKeptForTheSameBuild(t *testing.T, s store.Store) {
	now := fixtureNow()
	seedCoordsBot(t, s, 1, "203.0.113.1", now, coordsGeo(60.2, 24.9, coordsNew))
	seedCoordsBot(t, s, 2, "203.0.113.1", now.Add(time.Minute), coordsGeo(48.1, 11.6, coordsNew))

	c := coordsOf(t, s, "203.0.113.1")
	if c == nil || c.Lat != 60.2 || c.Lon != 24.9 {
		t.Fatalf("Coords = %+v after a second look at the same build, want the first 60.2 and 24.9", c)
	}
}

func checkCoordsReplacedByNewerBuild(t *testing.T, s store.Store) {
	now := fixtureNow()
	seedCoordsBot(t, s, 1, "203.0.113.1", now, coordsGeo(52.5, 13.4, coordsOld))
	seedCoordsBot(t, s, 2, "203.0.113.1", now.Add(time.Minute), coordsGeo(48.1, 11.6, coordsNew))

	c := coordsOf(t, s, "203.0.113.1")
	if c == nil || c.Lat != 48.1 || c.Lon != 11.6 {
		t.Fatalf("Coords = %+v, want the newer 48.1 and 11.6", c)
	}
	if got := candidatesOf(t, s, coordsNew, 10); len(got) != 0 {
		t.Fatalf("bot with coordinates of the newest build is a candidate: %v", got)
	}
}

func checkCoordsKeptForOlderBuild(t *testing.T, s store.Store) {
	now := fixtureNow()
	seedCoordsBot(t, s, 1, "203.0.113.1", now, coordsGeo(60.2, 24.9, coordsNew))
	seedCoordsBot(t, s, 2, "203.0.113.1", now.Add(time.Minute), coordsGeo(52.5, 13.4, coordsOld))

	c := coordsOf(t, s, "203.0.113.1")
	if c == nil || c.Lat != 60.2 || c.Lon != 24.9 {
		t.Fatalf("Coords = %+v, want the newer 60.2 and 24.9 kept", c)
	}
}

func checkNullCoordinatesKeepTheBuildTime(t *testing.T, s store.Store) {
	seedCoordsBot(t, s, 1, "198.51.100.9", fixtureNow(), coordsNullGeo(coordsOld))

	if c := coordsOf(t, s, "198.51.100.9"); c != nil {
		t.Fatalf("Coords = %+v, want null for an address without an entry", *c)
	}
	if got := candidatesOf(t, s, coordsOld, 10); len(got) != 0 {
		t.Fatalf("address looked up in the same build is a candidate: %v", got)
	}
	if got := candidatesOf(t, s, coordsNew, 10); len(got) != 1 {
		t.Fatalf("address without an entry is not a candidate of a newer build: %v", got)
	}
}

func checkBackfillCandidatesAreUnsetOrOlderInAddressOrder(t *testing.T, s store.Store) {
	now := fixtureNow()
	seedCoordsBot(t, s, 1, "203.0.113.3", now, store.Geo{})
	seedCoordsBot(t, s, 2, "203.0.113.2", now, coordsGeo(60.2, 24.9, coordsOld))
	seedCoordsBot(t, s, 3, "203.0.113.4", now, coordsGeo(48.1, 11.6, coordsNew))
	seedCoordsBot(t, s, 4, "203.0.113.1", now, store.Geo{})

	got := candidatesOf(t, s, coordsNew, 10)
	want := []netip.Addr{netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("203.0.113.3")}
	mustLen(t, "candidates", len(got), len(want))
	for i := range want {
		wantEqual(t, "candidate", got[i], want[i])
	}
	mustLen(t, "candidates limited to one", len(candidatesOf(t, s, coordsNew, 1)), 1)
}

func checkSetCoordinatesAppliesOnlyWhereOlder(t *testing.T, s store.Store) {
	now := fixtureNow()
	seedCoordsBot(t, s, 1, "203.0.113.1", now, store.Geo{})
	seedCoordsBot(t, s, 2, "203.0.113.2", now, coordsGeo(60.2, 24.9, coordsNew))

	n, err := s.SetCoordinates(context.Background(), []store.CoordsUpdate{
		{IP: netip.MustParseAddr("203.0.113.1"), Coords: &store.Coordinates{Lat: 48.1, Lon: 11.6}, BuiltAt: coordsNew},
		{IP: netip.MustParseAddr("203.0.113.2"), Coords: &store.Coordinates{Lat: 52.5, Lon: 13.4}, BuiltAt: coordsOld},
	})
	if err != nil {
		t.Fatalf("SetCoordinates: %v", err)
	}
	mustLen(t, "changed bots", n, 1)
	if c := coordsOf(t, s, "203.0.113.1"); c == nil || c.Lat != 48.1 || c.Lon != 11.6 {
		t.Fatalf("Coords of the unset bot = %+v, want 48.1 and 11.6", c)
	}
	if c := coordsOf(t, s, "203.0.113.2"); c == nil || c.Lat != 60.2 || c.Lon != 24.9 {
		t.Fatalf("Coords of the newer bot = %+v, want them kept", c)
	}
}

func checkSetCoordinatesWithNilStoresNullAndBuild(t *testing.T, s store.Store) {
	seedCoordsBot(t, s, 1, "203.0.113.1", fixtureNow(), store.Geo{})

	if _, err := s.SetCoordinates(context.Background(), []store.CoordsUpdate{
		{IP: netip.MustParseAddr("203.0.113.1"), BuiltAt: coordsNew},
	}); err != nil {
		t.Fatalf("SetCoordinates: %v", err)
	}
	if c := coordsOf(t, s, "203.0.113.1"); c != nil {
		t.Fatalf("Coords = %+v, want null", *c)
	}
	if got := candidatesOf(t, s, coordsNew, 10); len(got) != 0 {
		t.Fatalf("bot looked up in the newest build is a candidate: %v", got)
	}
}

func checkMapGroupsBotsAtOneCoordinate(t *testing.T, s store.Store) {
	now := fixtureNow()
	at := coordsGeo(60.2, 24.9, coordsNew)
	// Bot 1 has 2 sessions, bot 2 has 3 and bot 3 has 5, all in the last 24 hours.
	id := 0
	for bot, sessions := range []int{2, 3, 5} {
		address := netip.AddrFrom4([4]byte{203, 0, 113, byte(bot + 1)}).String()
		for k := range sessions {
			id++
			seedCoordsBot(t, s, id, address, now.Add(-time.Duration(k+1)*time.Hour), at)
		}
	}

	points := mapPointsOf(t, s, now.Add(-24*time.Hour), 500)
	mustLen(t, "points", len(points), 1)
	p := points[0]
	wantEqual(t, "lat", p.Lat, 60.2)
	wantEqual(t, "lon", p.Lon, 24.9)
	mustLen(t, "bots", p.Bots, 3)
	mustLen(t, "sessions", p.Sessions, 10)
	wantTime(t, "lastSeen", p.LastSeen, now.Add(-time.Hour))
}

func checkMapCountsOnlySessionsSinceCutoff(t *testing.T, s store.Store) {
	now := fixtureNow()
	// Bot 1 was seen only 8 days ago. Bot 2 has one session in the window and one older one.
	seedCoordsBot(t, s, 1, "203.0.113.1", now.Add(-8*24*time.Hour), coordsGeo(52.5, 13.4, coordsNew))
	seedCoordsBot(t, s, 2, "203.0.113.2", now.Add(-time.Hour), coordsGeo(48.1, 11.6, coordsNew))
	seedCoordsBot(t, s, 3, "203.0.113.2", now.Add(-10*24*time.Hour), coordsGeo(48.1, 11.6, coordsNew))

	points := mapPointsOf(t, s, now.Add(-7*24*time.Hour), 500)
	mustLen(t, "points", len(points), 1)
	wantEqual(t, "point lat", points[0].Lat, 48.1)
	mustLen(t, "sessions", points[0].Sessions, 1)
	mustLen(t, "bots", points[0].Bots, 1)
}

func checkMapIncludesSessionAtCutoff(t *testing.T, s store.Store) {
	now := fixtureNow()
	cutoff := now.Add(-24 * time.Hour)
	seedCoordsBot(t, s, 1, "203.0.113.1", cutoff, coordsGeo(60.2, 24.9, coordsNew))

	points := mapPointsOf(t, s, cutoff, 500)
	mustLen(t, "points", len(points), 1)
}

func checkMapExcludesSuppressedAndUnlocatedBots(t *testing.T, s store.Store) {
	now := fixtureNow()
	seedCoordsBot(t, s, 1, "203.0.113.1", now, coordsGeo(52.5, 13.4, coordsNew))
	seedCoordsBot(t, s, 2, "203.0.113.2", now, store.Geo{})
	mustSuppress(t, s, netip.MustParseAddr("203.0.113.1"), "test")

	points := mapPointsOf(t, s, now.Add(-24*time.Hour), 500)
	mustLen(t, "points", len(points), 0)
}

func checkMapSortsByBotsThenLatitudeAndCaps(t *testing.T, s store.Store) {
	now := fixtureNow()
	id := 0
	// add writes bots bots at lat and lon; each group has its own third octet of the address.
	add := func(third byte, lat, lon float64, bots int) {
		for bot := range bots {
			address := netip.AddrFrom4([4]byte{203, 0, third, byte(bot + 1)}).String()
			id++
			seedCoordsBot(t, s, id, address, now, coordsGeo(lat, lon, coordsNew))
		}
	}
	add(1, 60.2, 24.9, 5)
	add(2, 52.5, 13.4, 4)
	add(3, 48.1, 11.6, 4)

	all := mapPointsOf(t, s, now.Add(-24*time.Hour), 500)
	mustLen(t, "points", len(all), 3)
	wantEqual(t, "first point", all[0].Lat, 60.2)
	wantEqual(t, "tie broken by latitude: second point", all[1].Lat, 48.1)
	wantEqual(t, "third point", all[2].Lat, 52.5)

	capped := mapPointsOf(t, s, now.Add(-24*time.Hour), 2)
	mustLen(t, "capped points", len(capped), 2)
	wantEqual(t, "capped first", capped[0].Lat, 60.2)
	wantEqual(t, "capped second", capped[1].Lat, 48.1)
}

func checkBotViewsCarryCoordinates(t *testing.T, s store.Store) {
	now := fixtureNow()
	seedCoordsBot(t, s, 1, "203.0.113.1", now, coordsGeo(60.2, 24.9, coordsNew))
	seedCoordsBot(t, s, 2, "203.0.113.2", now.Add(time.Minute), store.Geo{})

	detail, ok, err := s.BotDetail(context.Background(), netip.MustParseAddr("203.0.113.1"), 10, 10, store.OffenseWindow{Now: now})
	if err != nil || !ok {
		t.Fatalf("BotDetail = (%v, %v), want the bot", ok, err)
	}
	if detail.Bot.Coords == nil || detail.Bot.Coords.Lat != 60.2 {
		t.Fatalf("detail Coords = %+v, want 60.2", detail.Bot.Coords)
	}
	acts := mustActivity(t, s, 10)
	for _, a := range acts {
		switch a.IP {
		case netip.MustParseAddr("203.0.113.1"):
			if a.Coords == nil || a.Coords.Lon != 24.9 {
				t.Fatalf("activity Coords = %+v, want 24.9", a.Coords)
			}
		case netip.MustParseAddr("203.0.113.2"):
			if a.Coords != nil {
				t.Fatalf("activity Coords = %+v, want nil for a bot without them", *a.Coords)
			}
		}
	}
}

// coordsCases are the coordinate cases of RunContract: the write rule, the backfill and the map.
var coordsCases = []struct {
	name string
	run  func(t *testing.T, s store.Store)
}{
	{"coordinates are stored on first sight", checkCoordsStoredOnFirstSight},
	{"coordinates are kept for a second look in the same build", checkCoordsKeptForTheSameBuild},
	{"coordinates are replaced by a newer build", checkCoordsReplacedByNewerBuild},
	{"coordinates are kept against an older build", checkCoordsKeptForOlderBuild},
	{"null coordinates keep the build time", checkNullCoordinatesKeepTheBuildTime},
	{"backfill candidates are unset or older bots in address order", checkBackfillCandidatesAreUnsetOrOlderInAddressOrder},
	{"SetCoordinates applies only where the stored build is older", checkSetCoordinatesAppliesOnlyWhereOlder},
	{"SetCoordinates with nil stores null and the build time", checkSetCoordinatesWithNilStoresNullAndBuild},
	{"map groups bots at one coordinate and counts their recent sessions", checkMapGroupsBotsAtOneCoordinate},
	{"map counts only sessions since the cutoff", checkMapCountsOnlySessionsSinceCutoff},
	{"map includes a session that starts at the cutoff", checkMapIncludesSessionAtCutoff},
	{"map excludes suppressed bots and bots without coordinates", checkMapExcludesSuppressedAndUnlocatedBots},
	{"map sorts by bots, then latitude, and caps the points", checkMapSortsByBotsThenLatitudeAndCaps},
	{"bot views carry the coordinates", checkBotViewsCarryCoordinates},
}
