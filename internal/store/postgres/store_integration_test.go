//go:build integration

package postgres

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// testTime is the fixed reference time of the tests; no test reads the system clock.
var testTime = time.Date(2026, 12, 5, 11, 58, 0, 0, time.UTC)

// handshake returns a handshake event of session sid at ts with a key derived from name.
func handshake(sid string, ip netip.Addr, ts time.Time, name string) store.Event {
	return store.Event{DedupKey: []byte(name), SessionID: sid, IP: ip, Time: ts, Kind: "handshake"}
}

// session returns an open session update.
func session(sid string, ip netip.Addr, started time.Time, stage store.Stage) store.SessionUpdate {
	return store.SessionUpdate{SessionID: sid, IP: ip, StartedAt: started, Stage: stage}
}

// seedTwoBots writes one session with one handshake for addresses 1 and 2, both at testTime.
func seedTwoBots(t *testing.T, f fixture) {
	t.Helper()
	b := store.Batch{
		Sessions: []store.SessionUpdate{
			session(sessionID(1), addr(1), testTime, store.StagePing),
			session(sessionID(2), addr(2), testTime, store.StagePing),
		},
		Events: []store.Event{
			handshake(sessionID(1), addr(1), testTime, "a1"),
			handshake(sessionID(2), addr(2), testTime, "a2"),
		},
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err != nil {
		t.Fatalf("seed bots: %v", err)
	}
}

func TestListBotsPagesThroughTiedLastSeenWithoutRepeats(t *testing.T) {
	f := newFixture(t)
	var b store.Batch
	for i := 1; i <= 5; i++ {
		b.Sessions = append(b.Sessions, session(sessionID(i), addr(i), testTime, store.StagePing))
		b.Events = append(b.Events, handshake(sessionID(i), addr(i), testTime, fmt.Sprintf("tie-%d", i)))
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err != nil {
		t.Fatalf("seed tied bots: %v", err)
	}

	var seen []netip.Addr
	var after *store.Keyset
	for page := 0; page < 10; page++ {
		rows, err := f.st.ListBots(t.Context(), store.BotFilter{Sort: store.SortLastSeen, After: after, Limit: 2})
		if err != nil {
			t.Fatalf("ListBots page %d: %v", page, err)
		}
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			seen = append(seen, r.IP)
		}
		last := rows[len(rows)-1]
		after = &store.Keyset{Time: last.LastSeen, IP: last.IP}
	}

	want := []netip.Addr{addr(5), addr(4), addr(3), addr(2), addr(1)}
	if fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Fatalf("paged bots = %v, want each bot once in address order %v", seen, want)
	}
}

func TestListBotsExcludesSuppressedAddress(t *testing.T) {
	f := newFixture(t)
	seedTwoBots(t, f)
	suppressDirectly(t, f, addr(1))

	rows, err := f.st.ListBots(t.Context(), store.BotFilter{Sort: store.SortLastSeen, Limit: 10})
	if err != nil {
		t.Fatalf("ListBots: %v", err)
	}
	if len(rows) != 1 || rows[0].IP != addr(2) {
		t.Fatalf("ListBots returned %d rows, want only the unsuppressed bot", len(rows))
	}
}

func TestBotDetailTreatsSuppressedAddressAsUnknown(t *testing.T) {
	f := newFixture(t)
	seedTwoBots(t, f)
	suppressDirectly(t, f, addr(1))

	_, ok, err := f.st.BotDetail(t.Context(), addr(1), 20, 200, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotDetail: %v", err)
	}
	if ok {
		t.Fatal("BotDetail returned a suppressed address")
	}
}

func TestActivityExcludesSuppressedAddress(t *testing.T) {
	f := newFixture(t)
	seedTwoBots(t, f)
	suppressDirectly(t, f, addr(1))

	rows, err := f.st.Activity(t.Context(), 10)
	if err != nil {
		t.Fatalf("Activity: %v", err)
	}
	if len(rows) != 1 || rows[0].IP != addr(2) {
		t.Fatalf("Activity returned %d rows, want only the unsuppressed bot", len(rows))
	}
}

func TestUniqueSourcesExcludesSuppressedAddress(t *testing.T) {
	f := newFixture(t)
	seedTwoBots(t, f)
	suppressDirectly(t, f, addr(1))

	n, err := f.st.UniqueSources(t.Context(), testTime.Add(-time.Hour))
	if err != nil {
		t.Fatalf("UniqueSources: %v", err)
	}
	if n != 1 {
		t.Fatalf("UniqueSources = %d, want 1 without the suppressed address", n)
	}
}

func TestWriteBatchSkipsEventsOfSuppressedAddress(t *testing.T) {
	f := newFixture(t)
	suppressDirectly(t, f, addr(1))
	b := store.Batch{
		Sessions: []store.SessionUpdate{
			session(sessionID(1), addr(1), testTime, store.StagePing),
			session(sessionID(2), addr(2), testTime, store.StagePing),
		},
		Events: []store.Event{
			handshake(sessionID(1), addr(1), testTime, "s1"),
			handshake(sessionID(2), addr(2), testTime, "s2"),
		},
	}

	res, err := f.st.WriteBatch(t.Context(), b)
	if err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}
	if res.SkippedSuppressed != 1 || res.Inserted != 1 {
		t.Fatalf("WriteResult = %+v, want 1 skipped and 1 inserted", res)
	}
	var stored int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM events WHERE ip = $1", addr(1)).Scan(&stored); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if stored != 0 {
		t.Fatalf("%d events of the suppressed address were stored", stored)
	}
}

func TestWriteBatchStoresDuplicateDedupKeyOnce(t *testing.T) {
	f := newFixture(t)
	first := store.Batch{
		Sessions: []store.SessionUpdate{session(sessionID(1), addr(1), testTime, store.StagePing)},
		Events: []store.Event{
			handshake(sessionID(1), addr(1), testTime, "same"),
			handshake(sessionID(1), addr(1), testTime, "same"),
		},
	}
	res, err := f.st.WriteBatch(t.Context(), first)
	if err != nil {
		t.Fatalf("first WriteBatch: %v", err)
	}
	if res.Inserted != 1 {
		t.Fatalf("first batch inserted %d events, want 1 for two identical lines", res.Inserted)
	}

	again := store.Batch{Events: []store.Event{handshake(sessionID(1), addr(1), testTime, "same")}}
	res, err = f.st.WriteBatch(t.Context(), again)
	if err != nil {
		t.Fatalf("second WriteBatch: %v", err)
	}
	if res.Inserted != 0 {
		t.Fatalf("re-read line inserted %d events, want 0", res.Inserted)
	}
}

func TestWriteBatchRecomputesDerivedBotFieldsFromSessions(t *testing.T) {
	f := newFixture(t)
	early := testTime.Add(-time.Hour)
	alex, steve, vanilla, fabric := "alex", "steve", "vanilla", "fabric"
	older := session(sessionID(1), addr(1), early, store.StageLogin)
	older.Username = &alex
	older.Brand = &vanilla
	newer := session(sessionID(2), addr(1), testTime, store.StagePayload)
	newer.Username = &steve
	newer.Brand = &fabric
	b := store.Batch{
		Sessions: []store.SessionUpdate{older, newer},
		Events: []store.Event{
			handshake(sessionID(1), addr(1), early, "old"),
			handshake(sessionID(2), addr(1), testTime, "new"),
		},
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}

	rows, err := f.st.ListBots(t.Context(), store.BotFilter{Sort: store.SortLastSeen, Limit: 10})
	if err != nil {
		t.Fatalf("ListBots: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("ListBots returned %d rows, want 1", len(rows))
	}
	got := rows[0]
	if got.Sessions != 2 {
		t.Errorf("Sessions = %d, want 2", got.Sessions)
	}
	if got.MaxStage != store.StagePayload {
		t.Errorf("MaxStage = %s, want payload", got.MaxStage)
	}
	if got.LastBrand == nil || *got.LastBrand != "fabric" {
		t.Errorf("LastBrand = %v, want fabric from the latest session with a brand", got.LastBrand)
	}
	if want := "steve,alex"; strings.Join(got.Usernames, ",") != want {
		t.Errorf("Usernames = %v, want most recent first %s", got.Usernames, want)
	}
	if !got.FirstSeen.Equal(early) {
		t.Errorf("FirstSeen = %v, want the earliest session start %v", got.FirstSeen, early)
	}
	if !got.LastSeen.Equal(testTime) {
		t.Errorf("LastSeen = %v, want the latest event %v", got.LastSeen, testTime)
	}
}

func TestWriteBatchRollsBackEverythingWhenAStatementFails(t *testing.T) {
	f := newFixture(t)
	// The event names a session that neither the batch nor the database holds: the foreign key fails.
	b := store.Batch{
		Sessions: []store.SessionUpdate{session(sessionID(1), addr(1), testTime, store.StagePing)},
		Events:   []store.Event{handshake(sessionID(9), addr(1), testTime, "orphan")},
		Cursor:   testTime,
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err == nil {
		t.Fatal("WriteBatch accepted an event without a session")
	}
	var sessions int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM sessions").Scan(&sessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if sessions != 0 {
		t.Fatalf("%d sessions were stored by a failed batch", sessions)
	}
	if _, ok, err := f.st.Cursor(t.Context()); err != nil || ok {
		t.Fatalf("Cursor after failed batch = ok %v, err %v; want no cursor", ok, err)
	}
}

func TestCursorDoesNotMoveBackwards(t *testing.T) {
	f := newFixture(t)
	later := testTime
	earlier := testTime.Add(-time.Minute)
	if _, err := f.st.WriteBatch(t.Context(), store.Batch{Cursor: later}); err != nil {
		t.Fatalf("WriteBatch with later cursor: %v", err)
	}
	if _, err := f.st.WriteBatch(t.Context(), store.Batch{Cursor: earlier}); err != nil {
		t.Fatalf("WriteBatch with earlier cursor: %v", err)
	}
	got, ok, err := f.st.Cursor(t.Context())
	if err != nil || !ok {
		t.Fatalf("Cursor = ok %v, err %v; want a stored position", ok, err)
	}
	if !got.Equal(later) {
		t.Fatalf("Cursor = %v, want the later position %v", got, later)
	}
}

func TestBotDetailReturnsNewestSessionsWithEventsInTimeOrder(t *testing.T) {
	f := newFixture(t)
	older := testTime.Add(-time.Hour)
	b := store.Batch{
		Sessions: []store.SessionUpdate{
			session(sessionID(1), addr(1), older, store.StagePing),
			session(sessionID(2), addr(1), testTime, store.StagePing),
		},
		Events: []store.Event{
			handshake(sessionID(1), addr(1), older, "o1"),
			handshake(sessionID(2), addr(1), testTime.Add(2*time.Second), "n2"),
			handshake(sessionID(2), addr(1), testTime.Add(time.Second), "n1"),
		},
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}

	detail, ok, err := f.st.BotDetail(t.Context(), addr(1), 1, 1, store.OffenseWindow{})
	if err != nil || !ok {
		t.Fatalf("BotDetail = ok %v, err %v", ok, err)
	}
	if len(detail.Sessions) != 1 {
		t.Fatalf("BotDetail returned %d sessions, want the newest 1", len(detail.Sessions))
	}
	s := detail.Sessions[0]
	if s.SessionID != sessionID(2) {
		t.Fatalf("newest session = %s, want %s", s.SessionID, sessionID(2))
	}
	if len(s.Events) != 1 || !s.Events[0].Time.Equal(testTime.Add(time.Second)) {
		t.Fatalf("events = %+v, want the first event in time order", s.Events)
	}
}

func TestSuppressDeletesOnlyTheAddressRows(t *testing.T) {
	f := newFixture(t)
	seedTwoBots(t, f)

	res, err := f.st.Suppress(t.Context(), addr(1), "operator request")
	if err != nil {
		t.Fatalf("Suppress: %v", err)
	}
	if res.Events != 1 || res.Sessions != 1 || res.Bots != 1 || res.AlreadySuppressed {
		t.Fatalf("SuppressResult = %+v, want one event, session and bot removed", res)
	}
	var remaining int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM bots WHERE ip = $1", addr(2)).Scan(&remaining); err != nil {
		t.Fatalf("count other bot: %v", err)
	}
	if remaining != 1 {
		t.Fatal("Suppress removed the bot of another address")
	}
}

func TestSuppressTwiceChangesNothingTheSecondTime(t *testing.T) {
	f := newFixture(t)
	seedTwoBots(t, f)
	if _, err := f.st.Suppress(t.Context(), addr(1), "operator request"); err != nil {
		t.Fatalf("first Suppress: %v", err)
	}

	res, err := f.st.Suppress(t.Context(), addr(1), "operator request")
	if err != nil {
		t.Fatalf("second Suppress: %v", err)
	}
	if !res.AlreadySuppressed || res.Events != 0 || res.Sessions != 0 || res.Bots != 0 {
		t.Fatalf("second SuppressResult = %+v, want already suppressed and nothing deleted", res)
	}
}

func TestRetainDeletesOldRowsAndRecomputesTheKeptBot(t *testing.T) {
	f := newFixture(t)
	now := testTime
	cutoff := now.Add(-store.RetentionWindow)
	old := now.Add(-400 * 24 * time.Hour)
	recent := now.Add(-24 * time.Hour)
	b := store.Batch{
		Sessions: []store.SessionUpdate{
			session(sessionID(1), addr(1), old, store.StagePing),
			session(sessionID(2), addr(1), recent, store.StagePing),
		},
		Events: []store.Event{
			handshake(sessionID(1), addr(1), old, "old"),
			handshake(sessionID(2), addr(1), recent, "recent"),
		},
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}

	// Chunks of one row exercise the loop of the retention run.
	res, err := f.st.Retain(t.Context(), cutoff, 1)
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	if res.Events != 1 || res.Sessions != 1 || res.Bots != 0 {
		t.Fatalf("RetentionResult = %+v, want one event and one session removed and the bot kept", res)
	}
	detail, ok, err := f.st.BotDetail(t.Context(), addr(1), 20, 200, store.OffenseWindow{})
	if err != nil || !ok {
		t.Fatalf("BotDetail after retention = ok %v, err %v", ok, err)
	}
	if detail.Bot.Sessions != 1 {
		t.Fatalf("Sessions = %d, want 1 retained session", detail.Bot.Sessions)
	}
	if !detail.Bot.FirstSeen.Equal(recent) {
		t.Fatalf("FirstSeen = %v, want the first retained session %v", detail.Bot.FirstSeen, recent)
	}
}
