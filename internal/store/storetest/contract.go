package storetest

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// RunContract runs the contract suite against the store that newStore returns. Every case gets a
// fresh store, so no case depends on another one or on their order.
//
// Not covered: a batch that races with a suppression. Only PostgreSQL can run that race, and its
// integration suite covers it.
func RunContract(t *testing.T, newStore func(t *testing.T) store.Store) {
	t.Helper()
	cases := []struct {
		name string
		run  func(t *testing.T, s store.Store)
	}{
		{"batch with one session and two events is readable through BotDetail and ListBots", checkBatchIsReadable},
		{"writing the same batch twice stores each event once", checkRewritingBatchStoresEventsOnce},
		{"identical events in one batch are stored once", checkIdenticalEventsInOneBatchStoredOnce},
		{"stage never decreases across batches", checkStageNeverDecreases},
		{"session end and duration come from the disconnect update", checkDisconnectSetsEndAndDuration},
		{"session without disconnect has no end and no duration", checkSessionWithoutDisconnectHasNoEnd},
		{"session start keeps the earliest time seen", checkSessionStartKeepsEarliest},
		{"session fields are replaced only by non-nil values", checkSessionFieldsReplacedOnlyWhenSet},
		{"event and session times keep microsecond precision", checkTimesKeepMicrosecondPrecision},
		{"geo fields replace non-nil values and keep the others", checkGeoReplacesOnlySetFields},
		{"cursor is absent before the first batch", checkCursorAbsentBeforeFirstBatch},
		{"cursor is stored with the batch", checkCursorIsStored},
		{"cursor never moves backwards", checkCursorNeverMovesBackwards},
		{"zero cursor leaves the stored cursor unchanged", checkZeroCursorKeepsStoredCursor},
		{"ListBots sorted by last seen lists the newest first", checkListSortedByLastSeen},
		{"ListBots sorted by first seen lists the newest first", checkListSortedByFirstSeen},
		{"ListBots sorted by sessions lists the most sessions first", checkListSortedBySessions},
		{"ListBots returns at most the limit", checkListLimitCapsRows},
		{"ListBots rejects an unknown sort key", checkListRejectsUnknownSortKey},
		{"keyset pagination returns each bot once when last seen ties", checkKeysetPaginationWithTies},
		{"ListBots filters by stage", checkListFiltersByStage},
		{"ListBots filters by country", checkListFiltersByCountry},
		{"ListBots query matches the start of the address", checkListQueryMatchesAddressStart},
		{"ListBots query matches the AS organisation case-insensitively", checkListQueryMatchesASOrgIgnoringCase},
		{"ListBots query treats percent and underscore literally", checkListQueryTreatsWildcardsLiterally},
		{"usernames keep the 20 most recent distinct names, newest first", checkUsernamesKeepTwentyMostRecent},
		{"last brand follows the latest session that has a brand", checkLastBrandFollowsLatestBrand},
		{"BotDetail returns at most sessionLimit newest sessions", checkDetailLimitsSessionsToNewest},
		{"BotDetail returns at most eventLimit earliest events per session", checkDetailLimitsEventsToEarliest},
		{"BotDetail keeps insertion order for events with the same time", checkDetailKeepsInsertionOrderForEqualTimes},
		{"BotDetail reports absence for an unknown address", checkDetailReportsUnknownAddress},
		{"Activity returns the newest sessions first, limited", checkActivityNewestFirstLimited},
		{"Activity rows carry the address, country, ASN and AS organisation", checkActivityRowsCarryBotFields},
		{"UniqueSources counts distinct handshake addresses since the given time", checkUniqueSourcesCountsHandshakes},
		{"SessionAddresses returns the stored address of a session written in a batch", checkSessionAddressesReturnsStoredIP},
		{"SessionAddresses omits session IDs that are not stored", checkSessionAddressesOmitsUnknownIDs},
		{"SessionAddresses of no session IDs is an empty map", checkSessionAddressesOfNoIDsIsEmpty},
		{"Suppress removes the address events, sessions and bot row", checkSuppressRemovesRows},
		{"Suppress leaves other bots untouched", checkSuppressLeavesOtherBots},
		{"a later batch skips the events of a suppressed address", checkLaterBatchSkipsSuppressedEvents},
		{"a second Suppress reports AlreadySuppressed with zero counts", checkSecondSuppressReportsAlreadySuppressed},
		{"suppressed bots are absent from ListBots", checkSuppressedAbsentFromList},
		{"suppressed bots are absent from BotDetail", checkSuppressedAbsentFromDetail},
		{"suppressed bots are absent from Activity", checkSuppressedAbsentFromActivity},
		{"suppressed addresses are not counted in UniqueSources", checkSuppressedNotCountedInUniqueSources},
		{"Retain keeps an event 364 days old and deletes one 366 days old", checkRetainKeepsEventInsideWindow},
		{"Retain keeps a bot seen yesterday with its retained sessions", checkRetainKeepsRecentBot},
		{"Retain in chunks of one row gives the same result", checkRetainInChunksOfOneRow},
	}
	cases = append(cases, groupCases...)
	cases = append(cases, coordsCases...)
	for _, c := range offenseCases {
		cases = append(cases, struct {
			name string
			run  func(t *testing.T, s store.Store)
		}{c.name, c.run})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.run(t, newStore(t))
		})
	}
}

// fixtureNow is the fixed reference time of the cases. It is read through the injected clock, so
// no case reads the system time.
func fixtureNow() time.Time {
	return clock.NewFake(time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)).Now()
}

// uuidOf returns the canonical lowercase UUID of test session n.
func uuidOf(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

// newEvent builds an event. Its dedup key is a hash of its fields, so identical arguments give an
// identical key. The optional text is the first element of text when present.
func newEvent(sessionID string, ip netip.Addr, at time.Time, kind string, text ...string) store.Event {
	ev := store.Event{SessionID: sessionID, IP: ip, Time: at, Kind: kind}
	if len(text) > 0 {
		value := text[0]
		ev.Text = &value
	}
	ev.DedupKey = dedupKeyOf(ev)
	return ev
}

// dedupKeyOf hashes the fields that identify an event.
func dedupKeyOf(ev store.Event) []byte {
	h := sha256.New()
	fmt.Fprintf(h, "session=%s\nip=%s\nts=%d\nkind=%s\n", ev.SessionID, ev.IP, ev.Time.UnixNano(), ev.Kind)
	if ev.Text != nil {
		fmt.Fprintf(h, "text=%q\n", *ev.Text)
	} else {
		fmt.Fprint(h, "text=<nil>\n")
	}
	return h.Sum(nil)
}

// newSessionUpdate builds the session data of one batch: the identity, the start and the stage.
func newSessionUpdate(sessionID string, ip netip.Addr, started time.Time, stage store.Stage) store.SessionUpdate {
	return store.SessionUpdate{SessionID: sessionID, IP: ip, StartedAt: started, Stage: stage}
}

// sessionSeed describes one session of a bot for seedSession.
type sessionSeed struct {
	sessionID string
	ip        netip.Addr
	stage     store.Stage
	started   time.Time
	last      time.Time // a chat line is stored at this time when it is later than started
	geo       store.Geo
}

// seedSession writes one session in its own batch: a handshake at its start and, when last is
// later, a chat line at last.
func seedSession(t *testing.T, s store.Store, sd sessionSeed) {
	t.Helper()
	events := []store.Event{newEvent(sd.sessionID, sd.ip, sd.started, ingest.EventHandshake)}
	if sd.last.After(sd.started) {
		events = append(events, newEvent(sd.sessionID, sd.ip, sd.last, ingest.EventChat, "hello"))
	}
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(sd.sessionID, sd.ip, sd.started, sd.stage)},
		Events:   events,
		Geo:      map[netip.Addr]store.Geo{sd.ip: sd.geo},
	})
}

// seedBot writes one ping session of the address, started and last seen at the given times.
func seedBot(t *testing.T, s store.Store, id int, address string, started, last time.Time) {
	t.Helper()
	seedSession(t, s, sessionSeed{
		sessionID: uuidOf(id),
		ip:        netip.MustParseAddr(address),
		stage:     store.StagePing,
		started:   started,
		last:      last,
	})
}

// seedSuppressFixture writes two bots. x has two sessions and three events. y has one session and
// one event. Both have a handshake, which makes them count in UniqueSources.
func seedSuppressFixture(t *testing.T, s store.Store, now time.Time) (x, y netip.Addr) {
	t.Helper()
	x = netip.MustParseAddr("203.0.113.7")
	y = netip.MustParseAddr("198.51.100.20")
	t0 := now.Add(-3 * time.Hour)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{
			newSessionUpdate(uuidOf(1), x, t0, store.StagePing),
			newSessionUpdate(uuidOf(2), x, t0.Add(2*time.Hour), store.StagePing),
			newSessionUpdate(uuidOf(3), y, t0.Add(30*time.Minute), store.StagePing),
		},
		Events: []store.Event{
			newEvent(uuidOf(1), x, t0, ingest.EventHandshake),
			newEvent(uuidOf(1), x, t0.Add(time.Minute), ingest.EventChat, "hi"),
			newEvent(uuidOf(2), x, t0.Add(2*time.Hour), ingest.EventHandshake),
			newEvent(uuidOf(3), y, t0.Add(30*time.Minute), ingest.EventHandshake),
		},
	})
	return x, y
}

// seedRetentionBot writes a bot first seen 400 days ago and seen again yesterday.
func seedRetentionBot(t *testing.T, s store.Store, now time.Time) netip.Addr {
	t.Helper()
	ip := netip.MustParseAddr("192.0.2.44")
	old := now.Add(-400 * 24 * time.Hour)
	yesterday := now.Add(-24 * time.Hour)
	seedSession(t, s, sessionSeed{sessionID: uuidOf(1), ip: ip, stage: store.StagePing, started: old, last: old})
	seedSession(t, s, sessionSeed{sessionID: uuidOf(2), ip: ip, stage: store.StagePing, started: yesterday, last: yesterday.Add(time.Hour)})
	return ip
}

func mustWrite(t *testing.T, s store.Store, b store.Batch) store.WriteResult {
	t.Helper()
	res, err := s.WriteBatch(context.Background(), b)
	if err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}
	return res
}

func mustList(t *testing.T, s store.Store, f store.BotFilter) []store.BotRow {
	t.Helper()
	rows, err := s.ListBots(context.Background(), f)
	if err != nil {
		t.Fatalf("ListBots: %v", err)
	}
	return rows
}

func mustDetail(t *testing.T, s store.Store, ip netip.Addr, sessionLimit, eventLimit int) store.BotDetail {
	t.Helper()
	detail, ok, err := s.BotDetail(context.Background(), ip, sessionLimit, eventLimit, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotDetail(%s): %v", ip, err)
	}
	if !ok {
		t.Fatalf("BotDetail(%s): ok is false, want the bot", ip)
	}
	return detail
}

func mustActivity(t *testing.T, s store.Store, limit int) []store.ActivityRow {
	t.Helper()
	rows, err := s.Activity(context.Background(), limit)
	if err != nil {
		t.Fatalf("Activity: %v", err)
	}
	return rows
}

func mustSuppress(t *testing.T, s store.Store, ip netip.Addr, reason string) store.SuppressResult {
	t.Helper()
	res, err := s.Suppress(context.Background(), ip, reason)
	if err != nil {
		t.Fatalf("Suppress(%s): %v", ip, err)
	}
	return res
}

func readCursor(t *testing.T, s store.Store) (time.Time, bool) {
	t.Helper()
	position, ok, err := s.Cursor(context.Background())
	if err != nil {
		t.Fatalf("Cursor: %v", err)
	}
	return position, ok
}

// ipsOf returns the addresses of the rows in order.
func ipsOf(rows []store.BotRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.IP.String())
	}
	return out
}

func mustLen(t *testing.T, what string, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %d, want %d", what, got, want)
	}
}

func wantEqual[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func wantTime(t *testing.T, what string, got, want time.Time) {
	t.Helper()
	if !got.Equal(want) {
		t.Errorf("%s = %s, want %s", what, got.Format(time.RFC3339Nano), want.Format(time.RFC3339Nano))
	}
}

func wantStrings(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

func wantStringPtr(t *testing.T, what string, got *string, want string) {
	t.Helper()
	if got == nil {
		t.Errorf("%s = nil, want %q", what, want)
		return
	}
	if *got != want {
		t.Errorf("%s = %q, want %q", what, *got, want)
	}
}

func wantInt32Ptr(t *testing.T, what string, got *int32, want int32) {
	t.Helper()
	if got == nil {
		t.Errorf("%s = nil, want %d", what, want)
		return
	}
	if *got != want {
		t.Errorf("%s = %d, want %d", what, *got, want)
	}
}

func wantNilPtr[T any](t *testing.T, what string, got *T) {
	t.Helper()
	if got != nil {
		t.Errorf("%s = %v, want nil", what, *got)
	}
}

func checkBatchIsReadable(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	started := now.Add(-2 * time.Hour)
	username, brand, protocol, intent := "alpha", "vanilla", "763", "login"
	asn, asOrg, country := int32(64500), "Example AS", "DE"
	su := newSessionUpdate(uuidOf(1), ip, started, store.StageLogin)
	su.Username, su.Brand, su.ProtocolVersion, su.Intent = &username, &brand, &protocol, &intent

	res := mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{su},
		Events: []store.Event{
			newEvent(uuidOf(1), ip, started, ingest.EventHandshake),
			newEvent(uuidOf(1), ip, started.Add(time.Minute), ingest.EventChat, "hi"),
		},
		Geo: map[netip.Addr]store.Geo{ip: {ASN: &asn, ASOrg: &asOrg, Country: &country}},
	})
	wantEqual(t, "Inserted", res.Inserted, 2)
	wantEqual(t, "SkippedSuppressed", res.SkippedSuppressed, 0)

	detail := mustDetail(t, s, ip, 20, 200)
	bot := detail.Bot
	wantEqual(t, "bot address", bot.IP, ip)
	wantTime(t, "bot FirstSeen", bot.FirstSeen, started)
	wantTime(t, "bot LastSeen", bot.LastSeen, started.Add(time.Minute))
	wantEqual(t, "bot Sessions", bot.Sessions, 1)
	wantEqual(t, "bot MaxStage", bot.MaxStage, store.StageLogin)
	wantStringPtr(t, "bot LastBrand", bot.LastBrand, "vanilla")
	wantStrings(t, "bot Usernames", bot.Usernames, []string{"alpha"})
	wantInt32Ptr(t, "bot ASN", bot.ASN, 64500)
	wantStringPtr(t, "bot ASOrg", bot.ASOrg, "Example AS")
	wantStringPtr(t, "bot Country", bot.Country, "DE")

	mustLen(t, "detail sessions", len(detail.Sessions), 1)
	session := detail.Sessions[0]
	wantEqual(t, "session id", session.SessionID, uuidOf(1))
	wantTime(t, "session StartedAt", session.StartedAt, started)
	wantEqual(t, "session Stage", session.Stage, store.StageLogin)
	wantStringPtr(t, "session Username", session.Username, "alpha")
	wantStringPtr(t, "session Brand", session.Brand, "vanilla")
	wantStringPtr(t, "session ProtocolVersion", session.ProtocolVersion, "763")
	wantStringPtr(t, "session Intent", session.Intent, "login")
	wantNilPtr(t, "session EndedAt", session.EndedAt)

	mustLen(t, "session events", len(session.Events), 2)
	wantEqual(t, "first event kind", session.Events[0].Kind, ingest.EventHandshake)
	wantTime(t, "first event time", session.Events[0].Time, started)
	wantEqual(t, "second event kind", session.Events[1].Kind, ingest.EventChat)
	wantTime(t, "second event time", session.Events[1].Time, started.Add(time.Minute))
	wantStringPtr(t, "chat text", session.Events[1].Text, "hi")

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 10})
	mustLen(t, "ListBots rows", len(rows), 1)
	wantStrings(t, "ListBots addresses", ipsOf(rows), []string{"192.0.2.10"})
	wantTime(t, "ListBots LastSeen", rows[0].LastSeen, started.Add(time.Minute))
}

func checkRewritingBatchStoresEventsOnce(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	started := now.Add(-time.Hour)
	batch := store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, started, store.StagePing)},
		Events: []store.Event{
			newEvent(uuidOf(1), ip, started, ingest.EventHandshake),
			newEvent(uuidOf(1), ip, started.Add(time.Minute), ingest.EventHandshake),
		},
	}
	wantEqual(t, "first Inserted", mustWrite(t, s, batch).Inserted, 2)
	wantEqual(t, "second Inserted", mustWrite(t, s, batch).Inserted, 0)

	detail := mustDetail(t, s, ip, 10, 10)
	mustLen(t, "sessions", len(detail.Sessions), 1)
	mustLen(t, "events", len(detail.Sessions[0].Events), 2)
}

func checkIdenticalEventsInOneBatchStoredOnce(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	started := now.Add(-time.Hour)
	res := mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, started, store.StagePing)},
		Events: []store.Event{
			newEvent(uuidOf(1), ip, started, ingest.EventHandshake),
			newEvent(uuidOf(1), ip, started, ingest.EventHandshake),
		},
	})
	wantEqual(t, "Inserted", res.Inserted, 1)

	detail := mustDetail(t, s, ip, 10, 10)
	mustLen(t, "sessions", len(detail.Sessions), 1)
	mustLen(t, "events", len(detail.Sessions[0].Events), 1)
}

func checkStageNeverDecreases(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := now.Add(-time.Hour)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0, store.StagePing)},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0, ingest.EventHandshake)},
	})
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0.Add(time.Minute), store.StagePayload)},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0.Add(time.Minute), ingest.EventPayload)},
	})
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0.Add(2*time.Minute), store.StagePing)},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0.Add(2*time.Minute), ingest.EventHandshake)},
	})

	detail := mustDetail(t, s, ip, 10, 10)
	mustLen(t, "sessions", len(detail.Sessions), 1)
	wantEqual(t, "session Stage", detail.Sessions[0].Stage, store.StagePayload)
	wantEqual(t, "bot MaxStage", detail.Bot.MaxStage, store.StagePayload)
}

func checkDisconnectSetsEndAndDuration(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := now.Add(-time.Hour)
	ended := t0.Add(4120 * time.Millisecond)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0, store.StageLogin)},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0, ingest.EventHandshake)},
	})
	duration := int32(4120)
	disconnect := newSessionUpdate(uuidOf(1), ip, ended, store.StageLogin)
	disconnect.EndedAt = &ended
	disconnect.DurationMs = &duration
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{disconnect},
		Events:   []store.Event{newEvent(uuidOf(1), ip, ended, ingest.EventDisconnect)},
	})

	session := mustDetail(t, s, ip, 10, 10).Sessions[0]
	if session.EndedAt == nil {
		t.Fatal("session EndedAt = nil, want the disconnect time")
	}
	wantTime(t, "session EndedAt", *session.EndedAt, ended)
	wantInt32Ptr(t, "session DurationMs", session.DurationMs, 4120)
}

func checkSessionWithoutDisconnectHasNoEnd(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := now.Add(-time.Hour)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0, store.StagePing)},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0, ingest.EventHandshake)},
	})

	session := mustDetail(t, s, ip, 10, 10).Sessions[0]
	wantNilPtr(t, "session EndedAt", session.EndedAt)
	wantNilPtr(t, "session DurationMs", session.DurationMs)
}

func checkSessionStartKeepsEarliest(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := now.Add(-3 * time.Hour)
	for _, start := range []time.Time{t0.Add(time.Hour), t0, t0.Add(2 * time.Hour)} {
		mustWrite(t, s, store.Batch{
			Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, start, store.StagePing)},
			Events:   []store.Event{newEvent(uuidOf(1), ip, start, ingest.EventHandshake)},
		})
	}

	session := mustDetail(t, s, ip, 10, 10).Sessions[0]
	wantTime(t, "session StartedAt", session.StartedAt, t0)
}

func checkSessionFieldsReplacedOnlyWhenSet(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := now.Add(-time.Hour)
	protocol, intent, server, alpha, vanilla := "763", "login", "play.example.net", "alpha", "vanilla"
	first := newSessionUpdate(uuidOf(1), ip, t0, store.StagePing)
	first.ProtocolVersion, first.Intent, first.ServerAddress = &protocol, &intent, &server
	first.Username, first.Brand = &alpha, &vanilla
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{first},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0, ingest.EventHandshake)},
	})

	beta := "beta"
	second := newSessionUpdate(uuidOf(1), ip, t0.Add(time.Minute), store.StagePing)
	second.Username = &beta
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{second},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0.Add(time.Minute), ingest.EventChat, "hi")},
	})

	session := mustDetail(t, s, ip, 10, 10).Sessions[0]
	wantStringPtr(t, "Username", session.Username, "beta")
	wantStringPtr(t, "Brand", session.Brand, "vanilla")
	wantStringPtr(t, "ProtocolVersion", session.ProtocolVersion, "763")
	wantStringPtr(t, "Intent", session.Intent, "login")
	wantStringPtr(t, "ServerAddress", session.ServerAddress, "play.example.net")
}

func checkTimesKeepMicrosecondPrecision(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	at := now.Add(time.Second + 123456789*time.Nanosecond)
	want := now.Add(time.Second + 123456*time.Microsecond)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, at, store.StagePing)},
		Events:   []store.Event{newEvent(uuidOf(1), ip, at, ingest.EventHandshake)},
	})

	detail := mustDetail(t, s, ip, 10, 10)
	mustLen(t, "sessions", len(detail.Sessions), 1)
	wantTime(t, "session StartedAt", detail.Sessions[0].StartedAt, want)
	mustLen(t, "events", len(detail.Sessions[0].Events), 1)
	wantTime(t, "event Time", detail.Sessions[0].Events[0].Time, want)
}

func checkGeoReplacesOnlySetFields(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := now.Add(-2 * time.Hour)
	asn, asOrg, germany, netherlands := int32(64500), "Example AS", "DE", "NL"
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0, store.StagePing)},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0, ingest.EventHandshake)},
		Geo:      map[netip.Addr]store.Geo{ip: {ASN: &asn, ASOrg: &asOrg, Country: &germany}},
	})
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(2), ip, t0.Add(time.Hour), store.StagePing)},
		Events:   []store.Event{newEvent(uuidOf(2), ip, t0.Add(time.Hour), ingest.EventHandshake)},
		Geo:      map[netip.Addr]store.Geo{ip: {Country: &netherlands}},
	})

	bot := mustDetail(t, s, ip, 10, 10).Bot
	wantInt32Ptr(t, "bot ASN", bot.ASN, 64500)
	wantStringPtr(t, "bot ASOrg", bot.ASOrg, "Example AS")
	wantStringPtr(t, "bot Country", bot.Country, "NL")
}

func checkCursorAbsentBeforeFirstBatch(t *testing.T, s store.Store) {
	_, ok := readCursor(t, s)
	wantEqual(t, "cursor present", ok, false)
}

func checkCursorIsStored(t *testing.T, s store.Store) {
	position := fixtureNow().Add(-5 * time.Minute)
	mustWrite(t, s, store.Batch{Cursor: position})

	got, ok := readCursor(t, s)
	wantEqual(t, "cursor present", ok, true)
	wantTime(t, "cursor", got, position)
}

func checkCursorNeverMovesBackwards(t *testing.T, s store.Store) {
	later := fixtureNow()
	earlier := later.Add(-5 * time.Minute)
	mustWrite(t, s, store.Batch{Cursor: later})
	mustWrite(t, s, store.Batch{Cursor: earlier})

	got, _ := readCursor(t, s)
	wantTime(t, "cursor", got, later)
}

func checkZeroCursorKeepsStoredCursor(t *testing.T, s store.Store) {
	position := fixtureNow().Add(-5 * time.Minute)
	mustWrite(t, s, store.Batch{Cursor: position})
	mustWrite(t, s, store.Batch{})

	got, ok := readCursor(t, s)
	wantEqual(t, "cursor present", ok, true)
	wantTime(t, "cursor", got, position)
}

// seedThreeBots writes A (last seen 1 hour ago), B (5 hours ago) and C (2 hours ago), each with
// one session that started one hour before its last sighting.
func seedThreeBots(t *testing.T, s store.Store, now time.Time) {
	t.Helper()
	seedBot(t, s, 1, "192.0.2.10", now.Add(-2*time.Hour), now.Add(-time.Hour))
	seedBot(t, s, 2, "198.51.100.20", now.Add(-6*time.Hour), now.Add(-5*time.Hour))
	seedBot(t, s, 3, "203.0.113.5", now.Add(-3*time.Hour), now.Add(-2*time.Hour))
}

func checkListSortedByLastSeen(t *testing.T, s store.Store) {
	seedThreeBots(t, s, fixtureNow())

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 10})
	wantStrings(t, "addresses", ipsOf(rows), []string{"192.0.2.10", "203.0.113.5", "198.51.100.20"})
}

func checkListSortedByFirstSeen(t *testing.T, s store.Store) {
	now := fixtureNow()
	seedBot(t, s, 1, "192.0.2.10", now.Add(-72*time.Hour), now.Add(-time.Hour))
	seedBot(t, s, 2, "198.51.100.20", now.Add(-24*time.Hour), now.Add(-time.Hour))
	seedBot(t, s, 3, "203.0.113.5", now.Add(-48*time.Hour), now.Add(-time.Hour))

	rows := mustList(t, s, store.BotFilter{Sort: store.SortFirstSeen, Limit: 10})
	wantStrings(t, "addresses", ipsOf(rows), []string{"198.51.100.20", "203.0.113.5", "192.0.2.10"})
}

func checkListSortedBySessions(t *testing.T, s store.Store) {
	now := fixtureNow()
	t0 := now.Add(-3 * time.Hour)
	// A has three sessions, C two and B one.
	seedBot(t, s, 1, "192.0.2.10", t0, t0)
	seedBot(t, s, 2, "192.0.2.10", t0.Add(time.Hour), t0.Add(time.Hour))
	seedBot(t, s, 3, "192.0.2.10", t0.Add(2*time.Hour), t0.Add(2*time.Hour))
	seedBot(t, s, 4, "203.0.113.5", t0, t0)
	seedBot(t, s, 5, "203.0.113.5", t0.Add(time.Hour), t0.Add(time.Hour))
	seedBot(t, s, 6, "198.51.100.20", t0, t0)

	rows := mustList(t, s, store.BotFilter{Sort: store.SortSessions, Limit: 10})
	mustLen(t, "rows", len(rows), 3)
	wantStrings(t, "addresses", ipsOf(rows), []string{"192.0.2.10", "203.0.113.5", "198.51.100.20"})
	wantEqual(t, "first row Sessions", rows[0].Sessions, 3)
}

func checkListLimitCapsRows(t *testing.T, s store.Store) {
	seedThreeBots(t, s, fixtureNow())

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 2})
	wantStrings(t, "addresses", ipsOf(rows), []string{"192.0.2.10", "203.0.113.5"})
}

func checkListRejectsUnknownSortKey(t *testing.T, s store.Store) {
	_, err := s.ListBots(context.Background(), store.BotFilter{Sort: store.SortKey("bogus"), Limit: 10})
	if err == nil {
		t.Error("ListBots with sort key \"bogus\": error is nil, want an error")
	}
}

func checkKeysetPaginationWithTies(t *testing.T, s store.Store) {
	now := fixtureNow()
	tied := now.Add(-time.Hour)
	for i := 1; i <= 5; i++ {
		seedSession(t, s, sessionSeed{
			sessionID: uuidOf(i),
			ip:        netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}),
			stage:     store.StagePing,
			started:   tied,
			last:      tied,
		})
	}
	seedSession(t, s, sessionSeed{
		sessionID: uuidOf(6),
		ip:        netip.AddrFrom4([4]byte{192, 0, 2, 9}),
		stage:     store.StagePing,
		started:   now,
		last:      now,
	})

	var got []string
	var after *store.Keyset
	for page := 0; page < 10; page++ {
		rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, After: after, Limit: 2})
		if len(rows) == 0 {
			break
		}
		got = append(got, ipsOf(rows)...)
		last := rows[len(rows)-1]
		after = &store.Keyset{Time: last.LastSeen, IP: last.IP}
	}
	wantStrings(t, "addresses across pages", got, []string{
		"192.0.2.9", "192.0.2.5", "192.0.2.4", "192.0.2.3", "192.0.2.2", "192.0.2.1",
	})
}

func checkListFiltersByStage(t *testing.T, s store.Store) {
	now := fixtureNow()
	started := now.Add(-2 * time.Hour)
	for i, sd := range []struct {
		address string
		stage   store.Stage
	}{
		{"192.0.2.10", store.StagePing},
		{"198.51.100.20", store.StagePayload},
		{"203.0.113.5", store.StageLogin},
	} {
		seedSession(t, s, sessionSeed{
			sessionID: uuidOf(i + 1),
			ip:        netip.MustParseAddr(sd.address),
			stage:     sd.stage,
			started:   started,
			last:      started,
		})
	}

	payload := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Stage: store.StagePayload, Limit: 10})
	wantStrings(t, "payload addresses", ipsOf(payload), []string{"198.51.100.20"})
	login := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Stage: store.StageLogin, Limit: 10})
	wantStrings(t, "login addresses", ipsOf(login), []string{"203.0.113.5"})
}

func checkListFiltersByCountry(t *testing.T, s store.Store) {
	now := fixtureNow()
	started := now.Add(-2 * time.Hour)
	germany, us := "DE", "US"
	seedSession(t, s, sessionSeed{sessionID: uuidOf(1), ip: netip.MustParseAddr("192.0.2.10"),
		stage: store.StagePing, started: started, geo: store.Geo{Country: &germany}})
	seedSession(t, s, sessionSeed{sessionID: uuidOf(2), ip: netip.MustParseAddr("198.51.100.20"),
		stage: store.StagePing, started: started, geo: store.Geo{Country: &us}})
	seedSession(t, s, sessionSeed{sessionID: uuidOf(3), ip: netip.MustParseAddr("203.0.113.5"),
		stage: store.StagePing, started: started})

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Country: "DE", Limit: 10})
	wantStrings(t, "DE addresses", ipsOf(rows), []string{"192.0.2.10"})
}

func checkListQueryMatchesAddressStart(t *testing.T, s store.Store) {
	now := fixtureNow()
	started := now.Add(-2 * time.Hour)
	seedBot(t, s, 1, "192.0.2.10", started, started)
	seedBot(t, s, 2, "203.0.113.5", started, started)
	seedBot(t, s, 3, "192.0.2.99", started, started)

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Query: "192.0.2.1", Limit: 10})
	wantStrings(t, "addresses", ipsOf(rows), []string{"192.0.2.10"})
}

func checkListQueryMatchesASOrgIgnoringCase(t *testing.T, s store.Store) {
	now := fixtureNow()
	started := now.Add(-2 * time.Hour)
	hetzner, contabo := "Hetzner Online GmbH", "Contabo GmbH"
	seedSession(t, s, sessionSeed{sessionID: uuidOf(1), ip: netip.MustParseAddr("192.0.2.10"),
		stage: store.StagePing, started: started, geo: store.Geo{ASOrg: &hetzner}})
	seedSession(t, s, sessionSeed{sessionID: uuidOf(2), ip: netip.MustParseAddr("203.0.113.5"),
		stage: store.StagePing, started: started, geo: store.Geo{ASOrg: &contabo}})

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Query: "HETZNER", Limit: 10})
	wantStrings(t, "addresses", ipsOf(rows), []string{"192.0.2.10"})
}

func checkListQueryTreatsWildcardsLiterally(t *testing.T, s store.Store) {
	now := fixtureNow()
	started := now.Add(-2 * time.Hour)
	withUnderscore, plain := "Example_Net 100%", "Examplexnet 100 percent"
	seedSession(t, s, sessionSeed{sessionID: uuidOf(1), ip: netip.MustParseAddr("192.0.2.10"),
		stage: store.StagePing, started: started, geo: store.Geo{ASOrg: &withUnderscore}})
	seedSession(t, s, sessionSeed{sessionID: uuidOf(2), ip: netip.MustParseAddr("203.0.113.5"),
		stage: store.StagePing, started: started, geo: store.Geo{ASOrg: &plain}})

	underscore := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Query: "_", Limit: 10})
	wantStrings(t, "underscore addresses", ipsOf(underscore), []string{"192.0.2.10"})
	percent := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Query: "%", Limit: 10})
	wantStrings(t, "percent addresses", ipsOf(percent), []string{"192.0.2.10"})
}

func checkUsernamesKeepTwentyMostRecent(t *testing.T, s store.Store) {
	start := fixtureNow().Add(-48 * time.Hour)
	ip := netip.MustParseAddr("192.0.2.10")
	// Sessions 0 to 24 each use their own name, one minute apart. Session 25 reuses the oldest
	// name, which makes that name the most recently used one.
	var sessions []store.SessionUpdate
	var events []store.Event
	for i := 0; i < 26; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		name := fmt.Sprintf("user-%02d", i)
		if i == 25 {
			name = "user-00"
		}
		su := newSessionUpdate(uuidOf(i+1), ip, at, store.StagePing)
		su.Username = &name
		sessions = append(sessions, su)
		events = append(events, newEvent(uuidOf(i+1), ip, at, ingest.EventHandshake))
	}
	mustWrite(t, s, store.Batch{Sessions: sessions, Events: events})

	want := []string{"user-00"}
	for n := 24; len(want) < 20; n-- {
		want = append(want, fmt.Sprintf("user-%02d", n))
	}
	wantStrings(t, "usernames", mustDetail(t, s, ip, 20, 10).Bot.Usernames, want)
}

func checkLastBrandFollowsLatestBrand(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := now.Add(-3 * time.Hour)
	vanilla, paper := "vanilla", "paper"
	first := newSessionUpdate(uuidOf(1), ip, t0, store.StagePing)
	first.Brand = &vanilla
	second := newSessionUpdate(uuidOf(2), ip, t0.Add(time.Hour), store.StagePing)
	second.Brand = &paper
	third := newSessionUpdate(uuidOf(3), ip, t0.Add(2*time.Hour), store.StagePing)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{first, second, third},
		Events: []store.Event{
			newEvent(uuidOf(1), ip, t0, ingest.EventHandshake),
			newEvent(uuidOf(2), ip, t0.Add(time.Hour), ingest.EventHandshake),
			newEvent(uuidOf(3), ip, t0.Add(2*time.Hour), ingest.EventHandshake),
		},
	})

	wantStringPtr(t, "LastBrand", mustDetail(t, s, ip, 10, 10).Bot.LastBrand, "paper")
}

func checkDetailLimitsSessionsToNewest(t *testing.T, s store.Store) {
	now := fixtureNow()
	t0 := now.Add(-3 * time.Hour)
	seedBot(t, s, 1, "192.0.2.10", t0, t0)
	seedBot(t, s, 2, "192.0.2.10", t0.Add(time.Hour), t0.Add(time.Hour))
	seedBot(t, s, 3, "192.0.2.10", t0.Add(2*time.Hour), t0.Add(2*time.Hour))

	detail := mustDetail(t, s, netip.MustParseAddr("192.0.2.10"), 2, 100)
	mustLen(t, "sessions", len(detail.Sessions), 2)
	wantEqual(t, "newest session id", detail.Sessions[0].SessionID, uuidOf(3))
	wantEqual(t, "second session id", detail.Sessions[1].SessionID, uuidOf(2))
	wantEqual(t, "bot Sessions counts all sessions", detail.Bot.Sessions, 3)
}

func checkDetailLimitsEventsToEarliest(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := now.Add(-time.Hour)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0, store.StagePing)},
		Events: []store.Event{
			newEvent(uuidOf(1), ip, t0.Add(3*time.Minute), ingest.EventChat, "c3"),
			newEvent(uuidOf(1), ip, t0.Add(time.Minute), ingest.EventChat, "c1"),
			newEvent(uuidOf(1), ip, t0, ingest.EventHandshake),
			newEvent(uuidOf(1), ip, t0.Add(2*time.Minute), ingest.EventChat, "c2"),
		},
	})

	events := mustDetail(t, s, ip, 10, 2).Sessions[0].Events
	mustLen(t, "events", len(events), 2)
	wantTime(t, "first event time", events[0].Time, t0)
	wantEqual(t, "first event kind", events[0].Kind, ingest.EventHandshake)
	wantTime(t, "second event time", events[1].Time, t0.Add(time.Minute))
	wantStringPtr(t, "second event text", events[1].Text, "c1")
}

func checkDetailKeepsInsertionOrderForEqualTimes(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := now.Add(-time.Hour)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0, store.StagePing)},
		Events: []store.Event{
			newEvent(uuidOf(1), ip, t0.Add(time.Minute), ingest.EventChat, "later"),
			newEvent(uuidOf(1), ip, t0, ingest.EventChat, "first"),
			newEvent(uuidOf(1), ip, t0, ingest.EventChat, "second"),
		},
	})

	events := mustDetail(t, s, ip, 10, 10).Sessions[0].Events
	mustLen(t, "events", len(events), 3)
	wantStringPtr(t, "first text", events[0].Text, "first")
	wantStringPtr(t, "second text", events[1].Text, "second")
	wantStringPtr(t, "third text", events[2].Text, "later")
}

func checkDetailReportsUnknownAddress(t *testing.T, s store.Store) {
	_, ok, err := s.BotDetail(context.Background(), netip.MustParseAddr("192.0.2.200"), 10, 10, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotDetail: %v", err)
	}
	wantEqual(t, "ok", ok, false)
}

func checkActivityNewestFirstLimited(t *testing.T, s store.Store) {
	now := fixtureNow()
	t0 := now.Add(-5 * time.Hour)
	seedBot(t, s, 1, "192.0.2.10", t0, t0)
	seedBot(t, s, 2, "198.51.100.20", t0.Add(time.Hour), t0.Add(time.Hour))
	seedBot(t, s, 3, "203.0.113.5", t0.Add(2*time.Hour), t0.Add(2*time.Hour))
	seedBot(t, s, 4, "192.0.2.10", t0.Add(3*time.Hour), t0.Add(3*time.Hour))

	rows := mustActivity(t, s, 3)
	mustLen(t, "rows", len(rows), 3)
	wantEqual(t, "first session", rows[0].Session.SessionID, uuidOf(4))
	wantEqual(t, "second session", rows[1].Session.SessionID, uuidOf(3))
	wantEqual(t, "third session", rows[2].Session.SessionID, uuidOf(2))
	for i, row := range rows {
		wantEqual(t, fmt.Sprintf("row %d events", i), len(row.Session.Events), 0)
	}
}

func checkActivityRowsCarryBotFields(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	asn, asOrg, country := int32(64500), "Example AS", "DE"
	seedSession(t, s, sessionSeed{sessionID: uuidOf(1), ip: ip, stage: store.StagePing,
		started: now.Add(-time.Hour), geo: store.Geo{ASN: &asn, ASOrg: &asOrg, Country: &country}})

	rows := mustActivity(t, s, 10)
	mustLen(t, "rows", len(rows), 1)
	row := rows[0]
	wantEqual(t, "IP", row.IP, ip)
	wantStringPtr(t, "Country", row.Country, "DE")
	wantInt32Ptr(t, "ASN", row.ASN, 64500)
	wantStringPtr(t, "ASOrg", row.ASOrg, "Example AS")
	wantEqual(t, "session id", row.Session.SessionID, uuidOf(1))
}

func checkUniqueSourcesCountsHandshakes(t *testing.T, s store.Store) {
	since := fixtureNow().Add(-2 * time.Hour)
	a := netip.MustParseAddr("192.0.2.10")
	b := netip.MustParseAddr("198.51.100.20")
	c := netip.MustParseAddr("203.0.113.5")
	d := netip.MustParseAddr("192.0.2.77")
	e := netip.MustParseAddr("192.0.2.88")
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{
			newSessionUpdate(uuidOf(1), a, since.Add(-time.Hour), store.StagePing),
			newSessionUpdate(uuidOf(2), b, since, store.StagePing),
			newSessionUpdate(uuidOf(3), c, since.Add(time.Hour), store.StagePing),
			newSessionUpdate(uuidOf(4), d, since.Add(time.Hour), store.StagePing),
			newSessionUpdate(uuidOf(5), e, since.Add(30*time.Minute), store.StagePing),
		},
		Events: []store.Event{
			// Before since: not counted.
			newEvent(uuidOf(1), a, since.Add(-time.Hour), ingest.EventHandshake),
			// Exactly at since: counted.
			newEvent(uuidOf(2), b, since, ingest.EventHandshake),
			// No handshake: not counted.
			newEvent(uuidOf(3), c, since.Add(time.Hour), ingest.EventChat, "hi"),
			// Two handshakes: counted once.
			newEvent(uuidOf(4), d, since.Add(time.Hour), ingest.EventHandshake),
			newEvent(uuidOf(4), d, since.Add(2*time.Hour), ingest.EventHandshake),
			newEvent(uuidOf(5), e, since.Add(30*time.Minute), ingest.EventHandshake),
		},
	})

	count, err := s.UniqueSources(context.Background(), since)
	if err != nil {
		t.Fatalf("UniqueSources: %v", err)
	}
	wantEqual(t, "UniqueSources", count, int64(3))
}

func checkSuppressRemovesRows(t *testing.T, s store.Store) {
	x, _ := seedSuppressFixture(t, s, fixtureNow())

	res := mustSuppress(t, s, x, "operator request")
	wantEqual(t, "removed events", res.Events, int64(3))
	wantEqual(t, "removed sessions", res.Sessions, int64(2))
	wantEqual(t, "removed bots", res.Bots, int64(1))
	wantEqual(t, "AlreadySuppressed", res.AlreadySuppressed, false)
}

func checkSuppressLeavesOtherBots(t *testing.T, s store.Store) {
	x, y := seedSuppressFixture(t, s, fixtureNow())
	mustSuppress(t, s, x, "operator request")

	detail := mustDetail(t, s, y, 10, 10)
	wantEqual(t, "other bot Sessions", detail.Bot.Sessions, 1)
	mustLen(t, "other bot sessions", len(detail.Sessions), 1)
	mustLen(t, "other bot events", len(detail.Sessions[0].Events), 1)
}

func checkLaterBatchSkipsSuppressedEvents(t *testing.T, s store.Store) {
	now := fixtureNow()
	x, y := seedSuppressFixture(t, s, now)
	mustSuppress(t, s, x, "operator request")

	res := mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{
			newSessionUpdate(uuidOf(4), x, now, store.StagePing),
			newSessionUpdate(uuidOf(5), y, now, store.StagePing),
		},
		Events: []store.Event{
			newEvent(uuidOf(4), x, now, ingest.EventHandshake),
			newEvent(uuidOf(4), x, now.Add(time.Second), ingest.EventChat, "again"),
			newEvent(uuidOf(5), y, now, ingest.EventHandshake),
		},
	})
	wantEqual(t, "Inserted", res.Inserted, 1)
	wantEqual(t, "SkippedSuppressed", res.SkippedSuppressed, 2)
	wantStrings(t, "ListBots addresses", ipsOf(mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 10})),
		[]string{y.String()})
}

func checkSecondSuppressReportsAlreadySuppressed(t *testing.T, s store.Store) {
	x, _ := seedSuppressFixture(t, s, fixtureNow())
	mustSuppress(t, s, x, "operator request")

	res := mustSuppress(t, s, x, "another reason")
	wantEqual(t, "AlreadySuppressed", res.AlreadySuppressed, true)
	wantEqual(t, "events", res.Events, int64(0))
	wantEqual(t, "sessions", res.Sessions, int64(0))
	wantEqual(t, "bots", res.Bots, int64(0))
}

func checkSuppressedAbsentFromList(t *testing.T, s store.Store) {
	x, y := seedSuppressFixture(t, s, fixtureNow())
	mustSuppress(t, s, x, "operator request")

	rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 10})
	wantStrings(t, "addresses", ipsOf(rows), []string{y.String()})
}

func checkSuppressedAbsentFromDetail(t *testing.T, s store.Store) {
	x, _ := seedSuppressFixture(t, s, fixtureNow())
	mustSuppress(t, s, x, "operator request")

	_, ok, err := s.BotDetail(context.Background(), x, 10, 10, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotDetail: %v", err)
	}
	wantEqual(t, "ok", ok, false)
}

func checkSuppressedAbsentFromActivity(t *testing.T, s store.Store) {
	x, y := seedSuppressFixture(t, s, fixtureNow())
	mustSuppress(t, s, x, "operator request")

	rows := mustActivity(t, s, 10)
	mustLen(t, "rows", len(rows), 1)
	wantEqual(t, "IP", rows[0].IP, y)
}

func checkSuppressedNotCountedInUniqueSources(t *testing.T, s store.Store) {
	now := fixtureNow()
	x, _ := seedSuppressFixture(t, s, now)
	since := now.Add(-4 * time.Hour)

	before, err := s.UniqueSources(context.Background(), since)
	if err != nil {
		t.Fatalf("UniqueSources: %v", err)
	}
	wantEqual(t, "UniqueSources before suppression", before, int64(2))

	mustSuppress(t, s, x, "operator request")
	after, err := s.UniqueSources(context.Background(), since)
	if err != nil {
		t.Fatalf("UniqueSources: %v", err)
	}
	wantEqual(t, "UniqueSources after suppression", after, int64(1))
}

func checkRetainKeepsEventInsideWindow(t *testing.T, s store.Store) {
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.50")
	kept := now.Add(-364 * 24 * time.Hour)
	dropped := now.Add(-366 * 24 * time.Hour)
	seedSession(t, s, sessionSeed{sessionID: uuidOf(1), ip: ip, stage: store.StagePing, started: kept, last: kept})
	seedSession(t, s, sessionSeed{sessionID: uuidOf(2), ip: ip, stage: store.StagePing, started: dropped, last: dropped})

	res, err := s.Retain(context.Background(), now.Add(-store.RetentionWindow), 10000)
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	wantEqual(t, "removed events", res.Events, int64(1))
	wantEqual(t, "removed sessions", res.Sessions, int64(1))
	wantEqual(t, "removed bots", res.Bots, int64(0))

	detail := mustDetail(t, s, ip, 10, 10)
	mustLen(t, "sessions", len(detail.Sessions), 1)
	wantEqual(t, "kept session id", detail.Sessions[0].SessionID, uuidOf(1))
	mustLen(t, "kept events", len(detail.Sessions[0].Events), 1)
	wantTime(t, "kept event time", detail.Sessions[0].Events[0].Time, kept)
}

func checkRetainKeepsRecentBot(t *testing.T, s store.Store) {
	checkRetentionScenario(t, s, 10000)
}

func checkRetainInChunksOfOneRow(t *testing.T, s store.Store) {
	checkRetentionScenario(t, s, 1)
}

// checkRetentionScenario runs Retain over seedRetentionBot with the given chunk size and checks
// the counts and the recomputed bot profile.
func checkRetentionScenario(t *testing.T, s store.Store, chunk int) {
	t.Helper()
	now := fixtureNow()
	ip := seedRetentionBot(t, s, now)
	yesterday := now.Add(-24 * time.Hour)

	res, err := s.Retain(context.Background(), now.Add(-store.RetentionWindow), chunk)
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	wantEqual(t, "removed events", res.Events, int64(1))
	wantEqual(t, "removed sessions", res.Sessions, int64(1))
	wantEqual(t, "removed bots", res.Bots, int64(0))

	detail := mustDetail(t, s, ip, 10, 10)
	wantTime(t, "FirstSeen", detail.Bot.FirstSeen, yesterday)
	wantTime(t, "LastSeen", detail.Bot.LastSeen, yesterday.Add(time.Hour))
	wantEqual(t, "Sessions", detail.Bot.Sessions, 1)
	mustLen(t, "sessions", len(detail.Sessions), 1)
	wantEqual(t, "kept session id", detail.Sessions[0].SessionID, uuidOf(2))
	mustLen(t, "kept events", len(detail.Sessions[0].Events), 2)
}

func checkSessionAddressesReturnsStoredIP(t *testing.T, s store.Store) {
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := fixtureNow().Add(-time.Hour)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0, store.StagePing)},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0, ingest.EventHandshake)},
	})

	got, err := s.SessionAddresses(context.Background(), []string{uuidOf(1)})
	if err != nil {
		t.Fatalf("SessionAddresses: %v", err)
	}
	mustLen(t, "addresses", len(got), 1)
	wantEqual(t, "address of the stored session", got[uuidOf(1)], ip)
}

func checkSessionAddressesOmitsUnknownIDs(t *testing.T, s store.Store) {
	ip := netip.MustParseAddr("192.0.2.10")
	t0 := fixtureNow().Add(-time.Hour)
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, t0, store.StagePing)},
		Events:   []store.Event{newEvent(uuidOf(1), ip, t0, ingest.EventHandshake)},
	})

	got, err := s.SessionAddresses(context.Background(), []string{uuidOf(1), uuidOf(2)})
	if err != nil {
		t.Fatalf("SessionAddresses: %v", err)
	}
	mustLen(t, "addresses", len(got), 1)
	if _, ok := got[uuidOf(2)]; ok {
		t.Errorf("address of the unknown session %s is present, want it absent", uuidOf(2))
	}
}

func checkSessionAddressesOfNoIDsIsEmpty(t *testing.T, s store.Store) {
	got, err := s.SessionAddresses(context.Background(), nil)
	if err != nil {
		t.Fatalf("SessionAddresses: %v", err)
	}
	if got == nil {
		t.Fatal("SessionAddresses(nil) = nil map, want an empty map")
	}
	mustLen(t, "addresses", len(got), 0)
}
