package storetest

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// groupSession describes one session of a bot for the group and filter cases.
type groupSession struct {
	id       int
	address  string
	started  time.Time
	last     time.Time // a chat line is stored at this time when it is later than started
	stage    store.Stage
	protocol *string
	brand    *string
	username *string
	server   *string
	geo      store.Geo
}

// writeGroupSession writes one session in its own batch, with the optional fields of the session
// update and the geo data of its address.
func writeGroupSession(t *testing.T, s store.Store, g groupSession) {
	t.Helper()
	ip := netip.MustParseAddr(g.address)
	sid := uuidOf(g.id)
	events := []store.Event{newEvent(sid, ip, g.started, ingest.EventHandshake)}
	if g.last.After(g.started) {
		events = append(events, newEvent(sid, ip, g.last, ingest.EventChat, "hello"))
	}
	su := newSessionUpdate(sid, ip, g.started, g.stage)
	su.ProtocolVersion = g.protocol
	su.Brand = g.brand
	su.Username = g.username
	su.ServerAddress = g.server
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{su},
		Events:   events,
		Geo:      map[netip.Addr]store.Geo{ip: g.geo},
	})
}

// mustGroups returns the groups of f, failing the case on error.
func mustGroups(t *testing.T, s store.Store, f store.GroupFilter) []store.GroupRow {
	t.Helper()
	rows, err := s.Groups(context.Background(), f)
	if err != nil {
		t.Fatalf("Groups(%s, %s): %v", f.By, f.Sort, err)
	}
	return rows
}

// groupKeys returns the keys of the groups in order.
func groupKeys(rows []store.GroupRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Key)
	}
	return out
}

// groupNamed returns the group with key, failing the case when it is absent.
func groupNamed(t *testing.T, rows []store.GroupRow, key string) store.GroupRow {
	t.Helper()
	for _, r := range rows {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("group %q is absent; keys are %q", key, groupKeys(rows))
	return store.GroupRow{}
}

func strPtr(v string) *string { return &v }

// seedNetworkBots writes the bots of the network cases: two bots of ASN 64500 (one with two
// sessions), one bot of ASN 64501 and two bots of ASN 10 and 2 for the ordering cases.
func seedNetworkBots(t *testing.T, s store.Store, now time.Time) {
	t.Helper()
	asn64500, asn64501 := int32(64500), int32(64501)
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-5 * time.Hour),
		last: now.Add(-4 * time.Hour), stage: store.StagePing, geo: store.Geo{ASN: &asn64500}})
	writeGroupSession(t, s, groupSession{id: 2, address: "192.0.2.10", started: now.Add(-2 * time.Hour),
		last: now.Add(-2 * time.Hour), stage: store.StageLogin, geo: store.Geo{ASN: &asn64500}})
	writeGroupSession(t, s, groupSession{id: 3, address: "198.51.100.20", started: now.Add(-3 * time.Hour),
		last: now.Add(-time.Hour), stage: store.StagePayload, geo: store.Geo{ASN: &asn64500}})
	writeGroupSession(t, s, groupSession{id: 4, address: "203.0.113.5", started: now.Add(-time.Hour),
		last: now.Add(-time.Hour), stage: store.StagePing, geo: store.Geo{ASN: &asn64501}})
}

func checkGroupsByASNAggregatesBots(t *testing.T, s store.Store) {
	now := fixtureNow()
	seedNetworkBots(t, s, now)

	rows := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortBots, Limit: 10})
	wantStrings(t, "keys", groupKeys(rows), []string{"64500", "64501"})

	g := groupNamed(t, rows, "64500")
	wantEqual(t, "64500 bots", g.Bots, 2)
	wantEqual(t, "64500 sessions", g.Sessions, 3)
	wantTime(t, "64500 firstSeen", g.FirstSeen, now.Add(-5*time.Hour))
	wantTime(t, "64500 lastSeen", g.LastSeen, now.Add(-time.Hour))
	wantEqual(t, "64500 maxStage", g.MaxStage, store.StagePayload)
	if g.ASN == nil || *g.ASN != 64500 {
		t.Errorf("64500 ASN = %v, want 64500", g.ASN)
	}
	if g.Country != nil {
		t.Errorf("64500 Country = %q, want nil for by=asn", *g.Country)
	}
	if g.ProtocolVersion != nil {
		t.Errorf("64500 ProtocolVersion = %d, want nil for by=asn", *g.ProtocolVersion)
	}

	one := groupNamed(t, rows, "64501")
	wantEqual(t, "64501 bots", one.Bots, 1)
	wantEqual(t, "64501 sessions", one.Sessions, 1)
	wantEqual(t, "64501 maxStage", one.MaxStage, store.StagePing)
}

func checkGroupsUnknownBucketHasNullKeys(t *testing.T, s store.Store) {
	now := fixtureNow()
	asn := int32(64500)
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-time.Hour), stage: store.StagePing})
	writeGroupSession(t, s, groupSession{id: 2, address: "198.51.100.20", started: now.Add(-time.Hour), stage: store.StagePing})
	writeGroupSession(t, s, groupSession{id: 3, address: "203.0.113.5", started: now.Add(-time.Hour), stage: store.StagePing,
		geo: store.Geo{ASN: &asn}})

	byASN := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortBots, Limit: 10})
	unknown := groupNamed(t, byASN, store.GroupKeyUnknown)
	wantEqual(t, "unknown bots", unknown.Bots, 2)
	if unknown.ASN != nil {
		t.Errorf("unknown ASN = %d, want nil", *unknown.ASN)
	}
	if unknown.ASOrg != nil {
		t.Errorf("unknown ASOrg = %q, want nil", *unknown.ASOrg)
	}

	byCountry := mustGroups(t, s, store.GroupFilter{By: store.GroupByCountry, Sort: store.GroupSortBots, Limit: 10})
	wantStrings(t, "country keys", groupKeys(byCountry), []string{store.GroupKeyUnknown})
	wantEqual(t, "country unknown bots", byCountry[0].Bots, 3)
	if byCountry[0].Country != nil {
		t.Errorf("country unknown Country = %q, want nil", *byCountry[0].Country)
	}
}

func checkGroupsSuppressedBotIsNotCounted(t *testing.T, s store.Store) {
	now := fixtureNow()
	asn := int32(64500)
	other := int32(64502)
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-3 * time.Hour),
		stage: store.StagePing, geo: store.Geo{ASN: &asn}})
	writeGroupSession(t, s, groupSession{id: 2, address: "198.51.100.20", started: now.Add(-2 * time.Hour),
		stage: store.StagePayload, geo: store.Geo{ASN: &asn}})
	writeGroupSession(t, s, groupSession{id: 3, address: "203.0.113.7", started: now.Add(-time.Hour),
		stage: store.StagePayload, geo: store.Geo{ASN: &other}})
	mustSuppress(t, s, netip.MustParseAddr("198.51.100.20"), "operator request")
	mustSuppress(t, s, netip.MustParseAddr("203.0.113.7"), "operator request")

	rows := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortBots, Limit: 10})
	wantStrings(t, "keys", groupKeys(rows), []string{"64500"})
	g := groupNamed(t, rows, "64500")
	wantEqual(t, "bots", g.Bots, 1)
	wantEqual(t, "sessions", g.Sessions, 1)
	wantEqual(t, "maxStage", g.MaxStage, store.StagePing)
}

func checkGroupsASOrgFollowsNewestBotWithOne(t *testing.T, s store.Store) {
	now := fixtureNow()
	asn := int32(64500)
	oldName, newName := "Old Name", "New Name"
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-5 * time.Hour),
		stage: store.StagePing, geo: store.Geo{ASN: &asn, ASOrg: &oldName}})
	writeGroupSession(t, s, groupSession{id: 2, address: "198.51.100.20", started: now.Add(-time.Hour),
		stage: store.StagePing, geo: store.Geo{ASN: &asn, ASOrg: &newName}})
	// The newest bot of the group has no organisation name; the newest name that exists wins.
	writeGroupSession(t, s, groupSession{id: 3, address: "203.0.113.5", started: now.Add(-30 * time.Minute),
		stage: store.StagePing, geo: store.Geo{ASN: &asn}})
	noName := int32(64501)
	writeGroupSession(t, s, groupSession{id: 4, address: "203.0.113.9", started: now.Add(-time.Hour),
		stage: store.StagePing, geo: store.Geo{ASN: &noName}})

	rows := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortBots, Limit: 10})
	org := groupNamed(t, rows, "64500").ASOrg
	if org == nil || *org != newName {
		t.Errorf("64500 ASOrg = %v, want %q", org, newName)
	}
	if got := groupNamed(t, rows, "64501").ASOrg; got != nil {
		t.Errorf("64501 ASOrg = %q, want nil", *got)
	}
}

func checkGroupsTieOrderIsKeyAscendingAsText(t *testing.T, s store.Store) {
	now := fixtureNow()
	asn2, asn10, asn64500 := int32(2), int32(10), int32(64500)
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-time.Hour),
		stage: store.StagePing, geo: store.Geo{ASN: &asn64500}})
	writeGroupSession(t, s, groupSession{id: 2, address: "192.0.2.11", started: now.Add(-30 * time.Minute),
		stage: store.StagePing, geo: store.Geo{ASN: &asn64500}})
	writeGroupSession(t, s, groupSession{id: 3, address: "198.51.100.20", started: now.Add(-time.Hour),
		stage: store.StagePing, geo: store.Geo{ASN: &asn2}})
	writeGroupSession(t, s, groupSession{id: 4, address: "203.0.113.5", started: now.Add(-time.Hour),
		stage: store.StagePing, geo: store.Geo{ASN: &asn10}})

	byBots := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortBots, Limit: 10})
	wantStrings(t, "bots order", groupKeys(byBots), []string{"64500", "10", "2"})

	bySessions := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortSessions, Limit: 10})
	wantStrings(t, "sessions order", groupKeys(bySessions), []string{"64500", "10", "2"})

	byLastSeen := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortLastSeen, Limit: 10})
	wantStrings(t, "last_seen order", groupKeys(byLastSeen), []string{"64500", "10", "2"})
}

func checkGroupsCountryKeysSortAsBytes(t *testing.T, s store.Store) {
	now := fixtureNow()
	de, us := "DE", "US"
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-time.Hour),
		stage: store.StagePing, geo: store.Geo{Country: &us}})
	writeGroupSession(t, s, groupSession{id: 2, address: "198.51.100.20", started: now.Add(-time.Hour),
		stage: store.StagePing, geo: store.Geo{Country: &de}})
	writeGroupSession(t, s, groupSession{id: 3, address: "203.0.113.5", started: now.Add(-time.Hour),
		stage: store.StagePing})

	rows := mustGroups(t, s, store.GroupFilter{By: store.GroupByCountry, Sort: store.GroupSortBots, Limit: 10})
	wantStrings(t, "keys", groupKeys(rows), []string{"DE", "US", store.GroupKeyUnknown})
	wantStringPtr(t, "DE country", rows[0].Country, "DE")
	if rows[0].ASN != nil || rows[0].ASOrg != nil {
		t.Errorf("DE ASN = %v, ASOrg = %v, want nil for by=country", rows[0].ASN, rows[0].ASOrg)
	}
}

func checkGroupsSortsAndLimits(t *testing.T, s store.Store) {
	now := fixtureNow()
	asn64500, asn64501 := int32(64500), int32(64501)
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-5 * time.Hour),
		last: now.Add(-4 * time.Hour), stage: store.StagePing, geo: store.Geo{ASN: &asn64500}})
	writeGroupSession(t, s, groupSession{id: 2, address: "192.0.2.10", started: now.Add(-3 * time.Hour),
		stage: store.StagePing, geo: store.Geo{ASN: &asn64500}})
	writeGroupSession(t, s, groupSession{id: 3, address: "203.0.113.5", started: now.Add(-6 * time.Hour),
		stage: store.StagePing, geo: store.Geo{ASN: &asn64501}})

	bySessions := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortSessions, Limit: 10})
	wantStrings(t, "sessions order", groupKeys(bySessions), []string{"64500", "64501"})
	wantEqual(t, "64500 sessions", bySessions[0].Sessions, 2)

	byLast := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortLastSeen, Limit: 10})
	wantStrings(t, "last_seen order", groupKeys(byLast), []string{"64500", "64501"})

	limited := mustGroups(t, s, store.GroupFilter{By: store.GroupByASN, Sort: store.GroupSortBots, Limit: 1})
	wantStrings(t, "limited keys", groupKeys(limited), []string{"64500"})
}

func checkListFiltersByASN(t *testing.T, s store.Store) {
	now := fixtureNow()
	started := now.Add(-2 * time.Hour)
	asn, other := int32(64500), int32(64501)
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: started, stage: store.StagePing,
		geo: store.Geo{ASN: &asn}})
	writeGroupSession(t, s, groupSession{id: 2, address: "198.51.100.20", started: started, stage: store.StagePing,
		geo: store.Geo{ASN: &other}})
	writeGroupSession(t, s, groupSession{id: 3, address: "203.0.113.5", started: started, stage: store.StagePing})
	writeGroupSession(t, s, groupSession{id: 4, address: "203.0.113.9", started: started, stage: store.StagePayload,
		geo: store.Geo{ASN: &asn}})

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, ASN: 64500, Limit: 10})
	wantStrings(t, "ASN 64500 addresses", ipsOf(rows), []string{"203.0.113.9", "192.0.2.10"})

	combined := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, ASN: 64500, Stage: store.StagePayload, Limit: 10})
	wantStrings(t, "ASN 64500 payload addresses", ipsOf(combined), []string{"203.0.113.9"})
}

func checkListFiltersByProtocolVersion(t *testing.T, s store.Store) {
	now := fixtureNow()
	v763, v767 := "763", "767"
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-3 * time.Hour),
		stage: store.StagePing, protocol: &v763})
	writeGroupSession(t, s, groupSession{id: 2, address: "192.0.2.10", started: now.Add(-2 * time.Hour),
		stage: store.StagePing, protocol: &v767})
	writeGroupSession(t, s, groupSession{id: 3, address: "198.51.100.20", started: now.Add(-2 * time.Hour),
		stage: store.StagePing, protocol: &v767})

	only763 := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Protocol: "763", Limit: 10})
	wantStrings(t, "763 addresses", ipsOf(only763), []string{"192.0.2.10"})

	both := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Protocol: "767", Limit: 10})
	wantStrings(t, "767 addresses", ipsOf(both), []string{"198.51.100.20", "192.0.2.10"})
}

func checkListFiltersByBrandUsernameServer(t *testing.T, s store.Store) {
	now := fixtureNow()
	started := now.Add(-2 * time.Hour)
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: started, stage: store.StagePing,
		brand: strPtr("vanilla"), username: strPtr("admin"), server: strPtr("play.example.net")})
	writeGroupSession(t, s, groupSession{id: 2, address: "198.51.100.20", started: started, stage: store.StagePing,
		brand: strPtr("fabric"), username: strPtr("adm"), server: strPtr("other.example.org")})

	brand := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Brand: "vanilla", Limit: 10})
	wantStrings(t, "brand addresses", ipsOf(brand), []string{"192.0.2.10"})

	admin := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Username: "admin", Limit: 10})
	wantStrings(t, "username admin addresses", ipsOf(admin), []string{"192.0.2.10"})

	adm := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Username: "adm", Limit: 10})
	wantStrings(t, "username adm addresses", ipsOf(adm), []string{"198.51.100.20"})

	server := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Server: "play.example.net", Limit: 10})
	wantStrings(t, "server addresses", ipsOf(server), []string{"192.0.2.10"})
}

func checkListFiltersEvaluateSessionsIndependently(t *testing.T, s store.Store) {
	now := fixtureNow()
	v763 := "763"
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-3 * time.Hour),
		stage: store.StagePing, protocol: &v763, username: strPtr("x")})
	writeGroupSession(t, s, groupSession{id: 2, address: "192.0.2.10", started: now.Add(-2 * time.Hour),
		stage: store.StagePing, username: strPtr("admin")})
	writeGroupSession(t, s, groupSession{id: 3, address: "198.51.100.20", started: now.Add(-2 * time.Hour),
		stage: store.StagePing, username: strPtr("admin")})

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Protocol: "763", Username: "admin", Limit: 10})
	wantStrings(t, "addresses", ipsOf(rows), []string{"192.0.2.10"})
}

// groupProtocolBots writes the bots of the protocol cases: A used 763 and 767, B used 763 only, C
// and E sent no usable protocol version.
func groupProtocolBots(t *testing.T, s store.Store, now time.Time) {
	t.Helper()
	v763, v767, abc := "763", "767", "abc"
	writeGroupSession(t, s, groupSession{id: 1, address: "192.0.2.10", started: now.Add(-3 * time.Hour),
		stage: store.StageLogin, protocol: &v763})
	writeGroupSession(t, s, groupSession{id: 2, address: "192.0.2.10", started: now.Add(-2 * time.Hour),
		stage: store.StagePayload, protocol: &v767})
	writeGroupSession(t, s, groupSession{id: 3, address: "198.51.100.20", started: now.Add(-time.Hour),
		stage: store.StagePing, protocol: &v763})
	writeGroupSession(t, s, groupSession{id: 4, address: "203.0.113.5", started: now.Add(-time.Hour),
		stage: store.StagePing})
	writeGroupSession(t, s, groupSession{id: 5, address: "203.0.113.9", started: now.Add(-time.Hour),
		stage: store.StagePing, protocol: &abc})
}

func checkGroupsByProtocolCountsBotPerVersion(t *testing.T, s store.Store) {
	now := fixtureNow()
	groupProtocolBots(t, s, now)

	rows := mustGroups(t, s, store.GroupFilter{By: store.GroupByProtocol, Sort: store.GroupSortBots, Limit: 10})
	wantStrings(t, "keys", groupKeys(rows), []string{"763", store.GroupKeyUnknown, "767"})

	v763 := groupNamed(t, rows, "763")
	wantEqual(t, "763 bots", v763.Bots, 2)
	wantEqual(t, "763 sessions", v763.Sessions, 2)
	wantEqual(t, "763 maxStage", v763.MaxStage, store.StagePayload)
	wantTime(t, "763 firstSeen", v763.FirstSeen, now.Add(-3*time.Hour))
	if v763.ProtocolVersion == nil || *v763.ProtocolVersion != 763 {
		t.Errorf("763 ProtocolVersion = %v, want 763", v763.ProtocolVersion)
	}

	v767 := groupNamed(t, rows, "767")
	wantEqual(t, "767 bots", v767.Bots, 1)
	wantEqual(t, "767 sessions", v767.Sessions, 1)
	wantEqual(t, "767 maxStage", v767.MaxStage, store.StagePayload)
	wantTime(t, "767 firstSeen", v767.FirstSeen, now.Add(-3*time.Hour))
	wantTime(t, "767 lastSeen", v767.LastSeen, now.Add(-2*time.Hour))

	unknown := groupNamed(t, rows, store.GroupKeyUnknown)
	wantEqual(t, "unknown bots", unknown.Bots, 2)
	if unknown.ProtocolVersion != nil {
		t.Errorf("unknown ProtocolVersion = %d, want nil", *unknown.ProtocolVersion)
	}
}

func checkGroupsByASNHasNoProtocolVersion(t *testing.T, s store.Store) {
	now := fixtureNow()
	groupProtocolBots(t, s, now)
	for _, by := range []store.GroupBy{store.GroupByASN, store.GroupByCountry} {
		for _, g := range mustGroups(t, s, store.GroupFilter{By: by, Sort: store.GroupSortBots, Limit: 10}) {
			if g.ProtocolVersion != nil {
				t.Errorf("%s group %q ProtocolVersion = %d, want nil", by, g.Key, *g.ProtocolVersion)
			}
		}
	}
}

// groupCases are the group and filter cases of the contract suite (tests 1.1 to 1.11 of tasks.md).
var groupCases = []struct {
	name string
	run  func(t *testing.T, s store.Store)
}{
	{"Groups by ASN sums bots, sessions and stage over each network", checkGroupsByASNAggregatesBots},
	{"Groups with no ASN or country form one unknown group with null keys", checkGroupsUnknownBucketHasNullKeys},
	{"Groups leave suppressed addresses out of every field", checkGroupsSuppressedBotIsNotCounted},
	{"Groups take the AS organisation of the newest bot that has one", checkGroupsASOrgFollowsNewestBotWithOne},
	{"Groups with equal sort values are ordered by key as bytes", checkGroupsTieOrderIsKeyAscendingAsText},
	{"Groups by country sort upper-case codes before unknown as bytes", checkGroupsCountryKeysSortAsBytes},
	{"Groups sort by sessions and last seen and honour the limit", checkGroupsSortsAndLimits},
	{"ListBots filters by ASN and never matches a bot without one", checkListFiltersByASN},
	{"ListBots filters by protocol version over any session", checkListFiltersByProtocolVersion},
	{"ListBots filters by brand, username and server over the sessions", checkListFiltersByBrandUsernameServer},
	{"ListBots evaluates each session filter over the sessions independently", checkListFiltersEvaluateSessionsIndependently},
	{"Groups by protocol count a bot once per version and count only that version's sessions", checkGroupsByProtocolCountsBotPerVersion},
	{"Groups by ASN and country have no protocol version", checkGroupsByASNHasNoProtocolVersion},
}
