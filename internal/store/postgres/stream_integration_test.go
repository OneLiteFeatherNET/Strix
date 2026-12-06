//go:build integration

package postgres

import (
	"context"
	"net/netip"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// notifyDeadline bounds a wait for a notification. It only fails a test that would hang: a passing
// test receives its notification at once.
const notifyDeadline = 10 * time.Second

// databaseDSN returns the connection string of the test database of f, not of the server default.
func databaseDSN(t *testing.T, f fixture) string {
	t.Helper()
	u, err := url.Parse(f.dsn)
	if err != nil {
		t.Fatalf("parse server connection string: %v", err)
	}
	u.Path = "/" + f.pool.Config().ConnConfig.Database
	return u.String()
}

// listen connects a notify source to the test database and returns it. The connection is closed
// when the test ends.
func listen(t *testing.T, f fixture) *NotifySource {
	t.Helper()
	src := NewNotifySource(databaseDSN(t, f))
	if err := src.Connect(t.Context()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { _ = src.Close(context.Background()) })
	return src
}

// nextPayload waits for the next notification of src.
func nextPayload(t *testing.T, src *NotifySource) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), notifyDeadline)
	defer cancel()
	payload, err := src.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v; want a notification", err)
	}
	return payload
}

// seedBot writes one session of the address i, so that the bot exists.
func seedBot(t *testing.T, f fixture, i int) {
	t.Helper()
	b := store.Batch{
		Sessions: []store.SessionUpdate{session(sessionID(i), addr(i), testTime, store.StagePing)},
		Events:   []store.Event{handshake(sessionID(i), addr(i), testTime, "seed"+sessionID(i))},
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err != nil {
		t.Fatalf("seed bot %d: %v", i, err)
	}
}

func TestNotifyReachesTheListenConnectionOutsideThePool(t *testing.T) {
	f := newFixture(t)
	src := listen(t, f)

	if _, err := f.pool.Exec(t.Context(), "SELECT pg_notify('strix_bots', '203.0.113.7')"); err != nil {
		t.Fatalf("pg_notify: %v", err)
	}
	if got := nextPayload(t, src); got != "203.0.113.7" {
		t.Errorf("payload = %q, want the notified address", got)
	}
}

func TestCommittedBatchNotifiesEachDistinctAddressOnce(t *testing.T) {
	f := newFixture(t)
	src := listen(t, f)

	b := store.Batch{
		Sessions: []store.SessionUpdate{
			session(sessionID(3), addr(3), testTime, store.StagePing),
			session(sessionID(4), addr(4), testTime, store.StagePing),
			session(sessionID(5), addr(3), testTime, store.StagePing),
		},
		Events: []store.Event{
			handshake(sessionID(3), addr(3), testTime, "n3"),
			handshake(sessionID(4), addr(4), testTime, "n4"),
			handshake(sessionID(5), addr(3), testTime, "n5"),
		},
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}

	got := []string{nextPayload(t, src), nextPayload(t, src)}
	slices.Sort(got)
	if want := []string{addr(3).String(), addr(4).String()}; !slices.Equal(got, want) {
		t.Fatalf("payloads = %q, want one per distinct address %q", got, want)
	}
	// Nothing else was sent for the batch: the next notification belongs to the next batch.
	seedBot(t, f, 12)
	if extra := nextPayload(t, src); extra != addr(12).String() {
		t.Errorf("notification %q arrived before the next batch; one batch must send exactly its distinct addresses", extra)
	}
}

func TestRolledBackBatchSendsNoNotification(t *testing.T) {
	f := newFixture(t)
	src := listen(t, f)

	// A trigger makes the cursor write fail after the notifications of the batch were sent, so the
	// whole transaction is rolled back.
	if _, err := f.pool.Exec(t.Context(), `
CREATE FUNCTION fail_cursor() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test cursor failure'; END $$;
CREATE TRIGGER fail_cursor BEFORE INSERT OR UPDATE ON ingest_cursor FOR EACH ROW EXECUTE FUNCTION fail_cursor();`); err != nil {
		t.Fatalf("install failing trigger: %v", err)
	}
	failing := store.Batch{
		Sessions: []store.SessionUpdate{session(sessionID(6), addr(6), testTime, store.StagePing)},
		Events:   []store.Event{handshake(sessionID(6), addr(6), testTime, "rolled-back")},
		Cursor:   testTime,
	}
	if _, err := f.st.WriteBatch(t.Context(), failing); err == nil {
		t.Fatal("WriteBatch with a failing cursor write returned nil")
	}
	if _, err := f.pool.Exec(t.Context(), "DROP TRIGGER fail_cursor ON ingest_cursor; DROP FUNCTION fail_cursor()"); err != nil {
		t.Fatalf("remove failing trigger: %v", err)
	}

	// A committed batch afterwards is the first notification the listener sees.
	seedBot(t, f, 7)
	if got := nextPayload(t, src); got != addr(7).String() {
		t.Errorf("first notification = %q, want %q: the rolled-back batch must not notify", got, addr(7))
	}
}

func TestTwoListenersReceiveTheSameBatchAndLoadTheSameItem(t *testing.T) {
	f := newFixture(t)
	replicaA := listen(t, f)
	replicaB := listen(t, f)
	seedBot(t, f, 8)
	if got := nextPayload(t, replicaA); got != addr(8).String() {
		t.Fatalf("replica A payload = %q, want %q", got, addr(8))
	}
	if got := nextPayload(t, replicaB); got != addr(8).String() {
		t.Fatalf("replica B payload = %q, want %q", got, addr(8))
	}

	rowsA, err := f.st.BotsByAddress(t.Context(), []netip.Addr{addr(8)}, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotsByAddress: %v", err)
	}
	rowsB, err := f.st.BotsByAddress(t.Context(), []netip.Addr{addr(8)}, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotsByAddress again: %v", err)
	}
	if len(rowsA) != 1 || len(rowsB) != 1 || rowsA[0].IP != rowsB[0].IP || rowsA[0].Sessions != 1 {
		t.Errorf("replicas loaded %+v and %+v, want the same bot with one session", rowsA, rowsB)
	}
}

func TestBotsByAddressSkipsSuppressedAndUnknownAddresses(t *testing.T) {
	f := newFixture(t)
	seedBot(t, f, 9)
	seedBot(t, f, 10)
	suppressDirectly(t, f, addr(9))

	rows, err := f.st.BotsByAddress(t.Context(), []netip.Addr{addr(9), addr(10), addr(11)}, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotsByAddress: %v", err)
	}
	if len(rows) != 1 || rows[0].IP != addr(10) {
		t.Errorf("BotsByAddress = %+v, want only the public bot %v", rows, addr(10))
	}
}

// quietWindow is how long a test waits for a notification that must not come. The wait is bounded
// because an absent notification has no event to wait for; a notification that is due arrives at
// once on the local test database, so the window is short.
const quietWindow = 500 * time.Millisecond

// assertNoNotification fails the test when src receives a notification within quietWindow.
func assertNoNotification(t *testing.T, src *NotifySource) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), quietWindow)
	defer cancel()
	if payload, err := src.Wait(ctx); err == nil {
		t.Fatalf("notification %q arrived for a batch that changed no bot; want none", payload)
	}
}

func TestReplayedBatchSendsNoNotification(t *testing.T) {
	f := newFixture(t)
	src := listen(t, f)

	b := store.Batch{
		Sessions: []store.SessionUpdate{session(sessionID(13), addr(13), testTime, store.StagePing)},
		Events:   []store.Event{handshake(sessionID(13), addr(13), testTime, "replay13")},
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err != nil {
		t.Fatalf("first WriteBatch: %v", err)
	}
	if got := nextPayload(t, src); got != addr(13).String() {
		t.Fatalf("first batch payload = %q, want %q", got, addr(13))
	}

	res, err := f.st.WriteBatch(t.Context(), b)
	if err != nil {
		t.Fatalf("replayed WriteBatch: %v", err)
	}
	if res.Inserted != 0 {
		t.Fatalf("replayed batch inserted %d events, want 0", res.Inserted)
	}
	assertNoNotification(t, src)
}

func TestBatchWithOneNewEventNotifiesOnlyItsAddress(t *testing.T) {
	f := newFixture(t)
	seedBot(t, f, 14)
	seedBot(t, f, 15)
	src := listen(t, f)

	b := store.Batch{
		Sessions: []store.SessionUpdate{
			session(sessionID(14), addr(14), testTime, store.StagePing),
			session(sessionID(15), addr(15), testTime, store.StagePing),
		},
		Events: []store.Event{
			handshake(sessionID(14), addr(14), testTime, "seed"+sessionID(14)),
			handshake(sessionID(14), addr(14), testTime.Add(time.Second), "new14"),
			handshake(sessionID(15), addr(15), testTime, "seed"+sessionID(15)),
		},
	}
	if _, err := f.st.WriteBatch(t.Context(), b); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}
	if got := nextPayload(t, src); got != addr(14).String() {
		t.Fatalf("payload = %q, want only the changed address %q", got, addr(14))
	}
	// The unchanged bot 15 was in the batch but must not have been announced: the next notification
	// belongs to the next batch.
	seedBot(t, f, 16)
	if got := nextPayload(t, src); got != addr(16).String() {
		t.Errorf("notification %q arrived before the next batch; the unchanged address must not be sent", got)
	}
}
