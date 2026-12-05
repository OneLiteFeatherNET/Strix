package postgres

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

func TestEscapeLikeEscapesBackslashPercentAndUnderscore(t *testing.T) {
	got := escapeLike(`50%_off\now`)
	want := `50\%\_off\\now`
	if got != want {
		t.Fatalf("escapeLike = %q, want %q", got, want)
	}
}

func TestEscapeLikeKeepsPlainText(t *testing.T) {
	if got := escapeLike("Example Hosting 2"); got != "Example Hosting 2" {
		t.Fatalf("escapeLike changed plain text to %q", got)
	}
}

func TestBotOrderColumnMapsEverySortKey(t *testing.T) {
	cases := map[store.SortKey]string{
		store.SortLastSeen:  "last_seen",
		store.SortFirstSeen: "first_seen",
		store.SortSessions:  "sessions",
	}
	for key, want := range cases {
		got, err := botOrderColumn(key)
		if err != nil {
			t.Fatalf("botOrderColumn(%q) returned error: %v", key, err)
		}
		if got != want {
			t.Fatalf("botOrderColumn(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestBotOrderColumnRejectsUnknownSortKey(t *testing.T) {
	if _, err := botOrderColumn(store.SortKey("country; DROP TABLE bots")); err == nil {
		t.Fatal("botOrderColumn accepted an unknown sort key")
	}
}

func TestDedupeEventsKeepsFirstOccurrenceOfEachKey(t *testing.T) {
	first := store.Event{DedupKey: []byte{1}, Kind: "handshake"}
	second := store.Event{DedupKey: []byte{2}, Kind: "login"}
	duplicate := store.Event{DedupKey: []byte{1}, Kind: "chat"}

	got := dedupeEvents([]store.Event{first, second, duplicate})
	if len(got) != 2 {
		t.Fatalf("dedupeEvents kept %d events, want 2", len(got))
	}
	if got[0].Kind != "handshake" || got[1].Kind != "login" {
		t.Fatalf("dedupeEvents kept %q and %q, want the first occurrences", got[0].Kind, got[1].Kind)
	}
}

func TestMergeSessionsKeepsEarliestStartAndHighestStage(t *testing.T) {
	early := time.Date(2026, 12, 5, 11, 58, 0, 0, time.UTC)
	late := early.Add(time.Minute)
	ip := netip.MustParseAddr("203.0.113.7")
	updates := []store.SessionUpdate{
		{SessionID: "s1", IP: ip, StartedAt: late, Stage: store.StageLogin},
		{SessionID: "s1", IP: ip, StartedAt: early, Stage: store.StagePing},
	}

	got := mergeSessions(updates)
	if len(got) != 1 {
		t.Fatalf("mergeSessions returned %d sessions, want 1", len(got))
	}
	if !got[0].StartedAt.Equal(early) {
		t.Fatalf("StartedAt = %v, want the earliest %v", got[0].StartedAt, early)
	}
	if got[0].Stage != store.StageLogin {
		t.Fatalf("Stage = %d, want the highest %d", got[0].Stage, store.StageLogin)
	}
}

func TestMergeSessionsReplacesValuesOnlyWhenTheLaterUpdateHasThem(t *testing.T) {
	ip := netip.MustParseAddr("203.0.113.7")
	name := "steve"
	brand := "vanilla"
	updates := []store.SessionUpdate{
		{SessionID: "s1", IP: ip, StartedAt: time.Unix(0, 0).UTC(), Username: &name},
		{SessionID: "s1", IP: ip, StartedAt: time.Unix(0, 0).UTC(), Brand: &brand},
	}

	got := mergeSessions(updates)[0]
	if got.Username == nil || *got.Username != "steve" {
		t.Fatalf("Username = %v, want the value of the first update kept", got.Username)
	}
	if got.Brand == nil || *got.Brand != "vanilla" {
		t.Fatalf("Brand = %v, want the value of the second update", got.Brand)
	}
}

func TestSuppressRejectsEmptyReasonBeforeTouchingTheDatabase(t *testing.T) {
	st := New(nil)
	_, err := st.Suppress(context.Background(), netip.MustParseAddr("203.0.113.7"), "")
	if err == nil {
		t.Fatal("Suppress accepted an empty reason")
	}
}

func TestSuppressRejectsReasonLongerThan200Characters(t *testing.T) {
	st := New(nil)
	reason := strings.Repeat("ä", 201)
	_, err := st.Suppress(context.Background(), netip.MustParseAddr("203.0.113.7"), reason)
	if err == nil {
		t.Fatal("Suppress accepted a 201-character reason")
	}
	if strings.Contains(err.Error(), "ä") {
		t.Fatal("the error for an invalid reason echoes the reason")
	}
}

func TestSuppressRejectsZeroAddressBeforeTouchingTheDatabase(t *testing.T) {
	st := New(nil)
	if _, err := st.Suppress(context.Background(), netip.Addr{}, "abuse report"); err == nil {
		t.Fatal("Suppress accepted the zero address")
	}
}

func TestLeaderAcquireErrorDoesNotContainDatabaseURL(t *testing.T) {
	const url = "postgres://strix:topsecret@[::1"
	_, err := NewLeader(url).Acquire(context.Background())
	if err == nil {
		t.Fatal("Acquire accepted an unparsable database URL")
	}
	if strings.Contains(err.Error(), "topsecret") || strings.Contains(err.Error(), "postgres://") {
		t.Fatalf("error leaks the database URL: %v", err)
	}
}
