package storetest

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// offensePolicy is the schedule of the contract cases: 1 h, 6 h, 24 h with a 30-day lookback.
func offensePolicy() store.BanPolicy {
	return store.BanPolicy{
		Durations: []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour},
		Lookback:  720 * time.Hour,
	}
}

// offenseWindow is the window of the public reads at fixtureNow.
func offenseWindow() store.OffenseWindow {
	now := fixtureNow()
	return store.OffenseWindow{Now: now, Since: now.Add(-720 * time.Hour)}
}

// ledgerOf returns the offense ledger of s. Every implementation of store.Store also implements it.
func ledgerOf(t *testing.T, s store.Store) store.OffenseLedger {
	t.Helper()
	l, ok := s.(store.OffenseLedger)
	if !ok {
		t.Fatalf("store %T does not implement store.OffenseLedger", s)
	}
	return l
}

// sessionWithBytes writes one session of ip whose disconnect record carries the given bytes.
func sessionWithBytes(t *testing.T, s store.Store, id int, ip netip.Addr, started time.Time, in, out *int64) {
	t.Helper()
	ended := started.Add(time.Minute)
	su := newSessionUpdate(uuidOf(id), ip, started, store.StagePing)
	su.EndedAt = &ended
	su.BytesIn = in
	su.BytesOut = out
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{su},
		Events:   []store.Event{newEvent(uuidOf(id), ip, started, "handshake")},
		Geo:      map[netip.Addr]store.Geo{ip: {}},
	})
}

func int64Ptr(v int64) *int64 { return &v }

// botOf returns the bot of ip from ListBots, failing the test when it is absent.
func botOf(t *testing.T, s store.Store, ip string) store.BotRow {
	t.Helper()
	for _, b := range mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 100, Window: offenseWindow()}) {
		if b.IP.String() == ip {
			return b
		}
	}
	t.Fatalf("bot %s is not listed", ip)
	return store.BotRow{}
}

func checkBotBytesAreSumOfMeasuredSessions(t *testing.T, s store.Store) {
	ip := netip.MustParseAddr("192.0.2.31")
	now := fixtureNow()
	sessionWithBytes(t, s, 31, ip, now.Add(-2*time.Hour), int64Ptr(1200), int64Ptr(5400))
	sessionWithBytes(t, s, 32, ip, now.Add(-time.Hour), int64Ptr(300), nil)

	b := botOf(t, s, ip.String())
	if b.BytesIn == nil || *b.BytesIn != 1500 {
		t.Errorf("bot bytesIn = %v, want 1500", b.BytesIn)
	}
	if b.BytesOut == nil || *b.BytesOut != 5400 {
		t.Errorf("bot bytesOut = %v, want 5400", b.BytesOut)
	}
	d := mustDetail(t, s, ip, 10, 10)
	if d.Sessions[0].BytesIn == nil || *d.Sessions[0].BytesIn != 300 || d.Sessions[0].BytesOut != nil {
		t.Errorf("newest session bytes = %v / %v, want 300 / nil", d.Sessions[0].BytesIn, d.Sessions[0].BytesOut)
	}
}

func checkReplayedBatchDoesNotCountBytesTwice(t *testing.T, s store.Store) {
	ip := netip.MustParseAddr("192.0.2.33")
	started := fixtureNow().Add(-time.Hour)
	sessionWithBytes(t, s, 33, ip, started, int64Ptr(1200), int64Ptr(10))
	sessionWithBytes(t, s, 33, ip, started, int64Ptr(1200), int64Ptr(10))

	b := botOf(t, s, ip.String())
	if b.BytesIn == nil || *b.BytesIn != 1200 {
		t.Errorf("bot bytesIn after a replay = %v, want 1200", b.BytesIn)
	}
}

func checkBotWithoutMeasuredSessionHasNullBytes(t *testing.T, s store.Store) {
	ip := netip.MustParseAddr("192.0.2.34")
	seedBot(t, s, 34, ip.String(), fixtureNow().Add(-time.Hour), fixtureNow().Add(-time.Hour))

	b := botOf(t, s, ip.String())
	if b.BytesIn != nil || b.BytesOut != nil {
		t.Errorf("bot without measured sessions = %v / %v, want nil / nil", b.BytesIn, b.BytesOut)
	}
}

func checkRetentionSubtractsBytesOfDeletedSessions(t *testing.T, s store.Store) {
	ip := netip.MustParseAddr("192.0.2.35")
	now := fixtureNow()
	sessionWithBytes(t, s, 35, ip, now.Add(-400*24*time.Hour), int64Ptr(1000), nil)
	sessionWithBytes(t, s, 36, ip, now.Add(-time.Hour), int64Ptr(500), nil)

	if _, err := s.Retain(context.Background(), now.Add(-store.RetentionWindow), 100); err != nil {
		t.Fatalf("Retain: %v", err)
	}
	b := botOf(t, s, ip.String())
	if b.BytesIn == nil || *b.BytesIn != 500 {
		t.Errorf("bot bytesIn after retention = %v, want 500", b.BytesIn)
	}
}

func checkTrafficSinceSumsSessionsInRange(t *testing.T, s store.Store) {
	now := fixtureNow()
	old := netip.MustParseAddr("192.0.2.37")
	recent := netip.MustParseAddr("192.0.2.38")
	sessionWithBytes(t, s, 37, old, now.Add(-8*24*time.Hour), int64Ptr(800), int64Ptr(80))
	sessionWithBytes(t, s, 38, recent, now.Add(-24*time.Hour), int64Ptr(200), nil)

	tr, err := s.TrafficSince(context.Background(), now.Add(-7*24*time.Hour))
	if err != nil {
		t.Fatalf("TrafficSince: %v", err)
	}
	if tr.BytesIn == nil || *tr.BytesIn != 200 {
		t.Errorf("bytesIn in range = %v, want 200", tr.BytesIn)
	}
	if tr.BytesOut != nil {
		t.Errorf("bytesOut in range = %v, want nil (no session in range has out bytes)", tr.BytesOut)
	}
}

func checkTrafficSinceIsNilWithoutValues(t *testing.T, s store.Store) {
	seedBot(t, s, 39, "192.0.2.39", fixtureNow().Add(-time.Hour), fixtureNow().Add(-time.Hour))

	tr, err := s.TrafficSince(context.Background(), fixtureNow().Add(-7*24*time.Hour))
	if err != nil {
		t.Fatalf("TrafficSince: %v", err)
	}
	if tr.BytesIn != nil || tr.BytesOut != nil {
		t.Errorf("traffic without values = %v / %v, want nil / nil", tr.BytesIn, tr.BytesOut)
	}
}

func checkOffensesEscalateWithinLookback(t *testing.T, s store.Store) {
	ledger := ledgerOf(t, s)
	ip := netip.MustParseAddr("198.51.100.41")
	now := fixtureNow()
	p := offensePolicy()

	first, err := ledger.ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: p, Opens: []store.NewOffense{{IP: ip, DetectedAt: now.Add(-48 * time.Hour)}},
	})
	if err != nil || len(first) != 1 {
		t.Fatalf("first ApplyOffenses = %v, %v", first, err)
	}
	if first[0].OffenseNumber != 1 || !first[0].BanUntil.Equal(now.Add(-48*time.Hour+time.Hour)) {
		t.Errorf("first offense = number %d until %v, want 1 and detection plus 1h", first[0].OffenseNumber, first[0].BanUntil)
	}
	if _, err := ledger.ApplyOffenses(context.Background(), store.OffenseChanges{
		Releases: []store.OffenseRelease{{IP: ip, At: now.Add(-47 * time.Hour), By: store.ReleasedByExpiry}},
	}); err != nil {
		t.Fatalf("release: %v", err)
	}
	second, err := ledger.ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: p, Opens: []store.NewOffense{{IP: ip, DetectedAt: now}},
	})
	if err != nil || len(second) != 1 {
		t.Fatalf("second ApplyOffenses = %v, %v", second, err)
	}
	if second[0].OffenseNumber != 2 {
		t.Errorf("second offense number = %d, want 2", second[0].OffenseNumber)
	}
	if got := second[0].BanUntil.Sub(now); got != 6*time.Hour {
		t.Errorf("second ban length = %v, want 6h", got)
	}
}

func checkReleaseMarksOffenseAndHidesItFromOpen(t *testing.T, s store.Store) {
	ip := netip.MustParseAddr("198.51.100.42")
	now := fixtureNow()
	if _, err := ledgerOf(t, s).ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: offensePolicy(), Opens: []store.NewOffense{{IP: ip, DetectedAt: now.Add(-time.Hour)}},
	}); err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := ledgerOf(t, s).ApplyOffenses(context.Background(), store.OffenseChanges{
		Releases: []store.OffenseRelease{{IP: ip, At: now, By: store.ReleasedByManual}},
	}); err != nil {
		t.Fatalf("release: %v", err)
	}

	open, err := ledgerOf(t, s).OpenOffenses(context.Background())
	if err != nil {
		t.Fatalf("OpenOffenses: %v", err)
	}
	for _, o := range open {
		if o.IP == ip {
			t.Errorf("released offense of %s is still open", ip)
		}
	}
}

func checkManualBanUsesFixedLength(t *testing.T, s store.Store) {
	ip := netip.MustParseAddr("198.51.100.43")
	now := fixtureNow()
	created, err := ledgerOf(t, s).ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: offensePolicy(), Opens: []store.NewOffense{{IP: ip, DetectedAt: now, Fixed: 24 * time.Hour}},
	})
	if err != nil || len(created) != 1 {
		t.Fatalf("manual ApplyOffenses = %v, %v", created, err)
	}
	if !created[0].BanUntil.Equal(now.Add(24 * time.Hour)) {
		t.Errorf("manual ban until = %v, want now plus 24h", created[0].BanUntil)
	}
	if created[0].ReleasedBy != nil {
		t.Errorf("manual ban released by %v at creation, want nil", *created[0].ReleasedBy)
	}
}

func checkBotViewsCarryActiveBanAndOffenseCount(t *testing.T, s store.Store) {
	ip := netip.MustParseAddr("198.51.100.44")
	now := fixtureNow()
	seedBot(t, s, 44, ip.String(), now.Add(-time.Hour), now.Add(-time.Hour))
	if _, err := ledgerOf(t, s).ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: offensePolicy(), Opens: []store.NewOffense{{IP: ip, DetectedAt: now.Add(-30 * time.Minute)}},
	}); err != nil {
		t.Fatalf("open: %v", err)
	}

	b := botOf(t, s, ip.String())
	if b.ActiveBan == nil || !b.ActiveBan.DetectedAt.Equal(now.Add(-30*time.Minute)) {
		t.Fatalf("active ban = %+v, want detected 30 minutes ago", b.ActiveBan)
	}
	if b.Offenses != 1 {
		t.Errorf("offenses in lookback = %d, want 1", b.Offenses)
	}
	if rows, err := s.BotsByAddress(context.Background(), []netip.Addr{ip}, offenseWindow()); err != nil || len(rows) != 1 || rows[0].ActiveBan == nil {
		t.Errorf("BotsByAddress: rows %v, err %v; want one row with an active ban", rows, err)
	}
	if d := mustDetail(t, s, ip, 10, 10); d.Bot.ActiveBan == nil {
		t.Errorf("BotDetail has no active ban")
	}
}

func checkRateLimitedFilterKeepsOnlyActiveBans(t *testing.T, s store.Store) {
	now := fixtureNow()
	banned := netip.MustParseAddr("198.51.100.45")
	clean := netip.MustParseAddr("198.51.100.46")
	seedBot(t, s, 45, banned.String(), now.Add(-time.Hour), now.Add(-time.Hour))
	seedBot(t, s, 46, clean.String(), now.Add(-time.Hour), now.Add(-time.Hour))
	if _, err := ledgerOf(t, s).ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: offensePolicy(), Opens: []store.NewOffense{{IP: banned, DetectedAt: now.Add(-time.Minute)}},
	}); err != nil {
		t.Fatalf("open: %v", err)
	}

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 100, RateLimited: true, Window: offenseWindow()})
	if len(rows) != 1 || rows[0].IP != banned {
		t.Errorf("rate-limited bots = %v, want only %s", ipsOf(rows), banned)
	}
}

func checkRateLimitedSourcesCountsActiveBansOfPublicAddresses(t *testing.T, s store.Store) {
	now := fixtureNow()
	active := netip.MustParseAddr("198.51.100.47")
	expired := netip.MustParseAddr("198.51.100.48")
	hidden := netip.MustParseAddr("198.51.100.49")
	if _, err := ledgerOf(t, s).ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: offensePolicy(),
		Opens: []store.NewOffense{
			{IP: active, DetectedAt: now.Add(-time.Minute)},
			{IP: expired, DetectedAt: now.Add(-48 * time.Hour)},
			{IP: hidden, DetectedAt: now.Add(-time.Minute)},
		},
	}); err != nil {
		t.Fatalf("open: %v", err)
	}
	mustSuppress(t, s, hidden, "test suppression")

	n, err := s.RateLimitedSources(context.Background(), now)
	if err != nil {
		t.Fatalf("RateLimitedSources: %v", err)
	}
	if n != 1 {
		t.Errorf("rate-limited sources = %d, want 1 (active, public)", n)
	}
}

func checkRetainDeletesOffensesOlderThanRetention(t *testing.T, s store.Store) {
	now := fixtureNow()
	old := netip.MustParseAddr("198.51.100.50")
	recent := netip.MustParseAddr("198.51.100.51")
	if _, err := ledgerOf(t, s).ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: offensePolicy(),
		Opens: []store.NewOffense{
			{IP: old, DetectedAt: now.Add(-400 * 24 * time.Hour), Fixed: time.Hour},
			{IP: recent, DetectedAt: now.Add(-30 * 24 * time.Hour), Fixed: time.Hour},
		},
	}); err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := ledgerOf(t, s).ApplyOffenses(context.Background(), store.OffenseChanges{
		Releases: []store.OffenseRelease{
			{IP: old, At: now.Add(-399 * 24 * time.Hour), By: store.ReleasedByExpiry},
			{IP: recent, At: now.Add(-29 * 24 * time.Hour), By: store.ReleasedByExpiry},
		},
	}); err != nil {
		t.Fatalf("release: %v", err)
	}

	res, err := s.Retain(context.Background(), now.Add(-store.RetentionWindow), 100)
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	if res.Offenses != 1 {
		t.Errorf("offenses deleted = %d, want 1", res.Offenses)
	}
}

// offenseCases are the contract cases of the rate-limit offenses and the traffic bytes. RunContract
// runs them with every store implementation.
var offenseCases = []struct {
	name string
	run  func(t *testing.T, s store.Store)
}{
	{"bot bytes are the sum of its measured sessions", checkBotBytesAreSumOfMeasuredSessions},
	{"a replayed batch does not count bytes twice", checkReplayedBatchDoesNotCountBytesTwice},
	{"a bot without measured sessions has null bytes", checkBotWithoutMeasuredSessionHasNullBytes},
	{"retention subtracts the bytes of the sessions it deletes", checkRetentionSubtractsBytesOfDeletedSessions},
	{"TrafficSince sums only sessions that started in the range", checkTrafficSinceSumsSessionsInRange},
	{"TrafficSince is nil without values", checkTrafficSinceIsNilWithoutValues},
	{"offense numbers escalate inside the lookback", checkOffensesEscalateWithinLookback},
	{"a released offense is no longer open", checkReleaseMarksOffenseAndHidesItFromOpen},
	{"a manual ban uses its fixed length", checkManualBanUsesFixedLength},
	{"bot views carry the active ban and the offense count", checkBotViewsCarryActiveBanAndOffenseCount},
	{"the rate-limited filter keeps only active bans", checkRateLimitedFilterKeepsOnlyActiveBans},
	{"rate-limited sources count active bans of public addresses", checkRateLimitedSourcesCountsActiveBansOfPublicAddresses},
	{"retention deletes offenses older than the retention window", checkRetainDeletesOffensesOlderThanRetention},
}
