//go:build integration

package postgres

import (
	"context"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// identityUUID is a client UUID fixture. Its full value must never reach a store view.
const identityUUID = "1a2b3c4d-1111-4222-8333-444455556666"

func strPtr(s string) *string { return &s }

// identitySession returns a session update of sid at started with a client identity.
func identitySession(sid string, ip netip.Addr, started time.Time, uuid, kind *string) store.SessionUpdate {
	u := session(sid, ip, started, store.StageLogin)
	u.ClientUUID = uuid
	u.ClientUUIDKind = kind
	return u
}

func TestWriteBatchStoresEmptyLoginNameAndListsItOnce(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	empty := ""
	steve := "steve"
	first := session(sessionID(1), addr(1), testTime, store.StageLogin)
	first.Username = &empty
	second := session(sessionID(2), addr(1), testTime.Add(time.Minute), store.StageLogin)
	second.Username = &steve
	third := session(sessionID(3), addr(1), testTime.Add(2*time.Minute), store.StageLogin)
	third.Username = &empty
	if _, err := f.st.WriteBatch(ctx, store.Batch{Sessions: []store.SessionUpdate{first, second, third}}); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}

	detail, ok, err := f.st.BotDetail(ctx, addr(1), 10, 0, store.OffenseWindow{})
	if err != nil || !ok {
		t.Fatalf("BotDetail: ok %v, err %v", ok, err)
	}
	if got := detail.Bot.Usernames; !reflect.DeepEqual(got, []string{"", "steve"}) {
		t.Errorf("Usernames = %q, want the empty name once, most recent first, then steve", got)
	}
	for _, s := range detail.Sessions {
		if s.SessionID == sessionID(1) && (s.Username == nil || *s.Username != "") {
			t.Errorf("session 1 Username = %v, want the empty string", s.Username)
		}
	}
}

func TestWriteBatchKeepsTheLoginNameOfAnEarlierSessionUpdate(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	empty := ""
	withName := session(sessionID(1), addr(1), testTime, store.StageLogin)
	withName.Username = &empty
	if _, err := f.st.WriteBatch(ctx, store.Batch{Sessions: []store.SessionUpdate{withName}}); err != nil {
		t.Fatalf("first WriteBatch: %v", err)
	}
	// A later batch of the same session without a name must not clear the stored empty name.
	if _, err := f.st.WriteBatch(ctx, store.Batch{Sessions: []store.SessionUpdate{session(sessionID(1), addr(1), testTime, store.StageLogin)}}); err != nil {
		t.Fatalf("second WriteBatch: %v", err)
	}

	detail, _, err := f.st.BotDetail(ctx, addr(1), 10, 0, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotDetail: %v", err)
	}
	if got := detail.Sessions[0].Username; got == nil || *got != "" {
		t.Errorf("Username = %v, want the stored empty string", got)
	}
}

func TestWriteBatchKeepsClientIdentityWhenALaterBatchHasNone(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	kind := "offline"
	if _, err := f.st.WriteBatch(ctx, store.Batch{Sessions: []store.SessionUpdate{
		identitySession(sessionID(1), addr(1), testTime, strPtr(identityUUID), &kind),
	}}); err != nil {
		t.Fatalf("first WriteBatch: %v", err)
	}
	if _, err := f.st.WriteBatch(ctx, store.Batch{Sessions: []store.SessionUpdate{
		session(sessionID(1), addr(1), testTime, store.StageLogin),
	}}); err != nil {
		t.Fatalf("second WriteBatch: %v", err)
	}

	detail, _, err := f.st.BotDetail(ctx, addr(1), 10, 0, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotDetail: %v", err)
	}
	s := detail.Sessions[0]
	if s.ClientUUIDPrefix == nil || *s.ClientUUIDPrefix != "1a2b3c4d" {
		t.Errorf("ClientUUIDPrefix = %v, want 1a2b3c4d kept", s.ClientUUIDPrefix)
	}
	if s.ClientUUIDKind == nil || *s.ClientUUIDKind != "offline" {
		t.Errorf("ClientUUIDKind = %v, want offline kept", s.ClientUUIDKind)
	}
}

func TestWriteBatchNotifiesABotWhoseSessionOnlyGainedIdentity(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	seedTwoBots(t, f)

	listener, err := f.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire listener: %v", err)
	}
	defer listener.Release()
	if _, err := listener.Exec(ctx, "LISTEN "+BotsChannel); err != nil {
		t.Fatalf("LISTEN: %v", err)
	}

	kind := "other"
	// Same stage, start and end as the seeded session: the update only adds the identity.
	identityOnly := session(sessionID(1), addr(1), testTime, store.StagePing)
	identityOnly.ClientUUID = strPtr(identityUUID)
	identityOnly.ClientUUIDKind = &kind
	if _, err := f.st.WriteBatch(ctx, store.Batch{Sessions: []store.SessionUpdate{identityOnly}}); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}

	// The guard only ends a failing run; a delivered notification returns at once.
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	n, err := listener.Conn().WaitForNotification(wait)
	if err != nil {
		t.Fatalf("wait for notification: %v", err)
	}
	if n.Payload != addr(1).String() {
		t.Errorf("notification payload = %q, want %q", n.Payload, addr(1).String())
	}
}

func TestBotDetailAndActivityReturnOnlyTheEightCharacterPrefix(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	kind := "offline"
	if _, err := f.st.WriteBatch(ctx, store.Batch{Sessions: []store.SessionUpdate{
		identitySession(sessionID(1), addr(1), testTime, strPtr(identityUUID), &kind),
	}}); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}

	detail, _, err := f.st.BotDetail(ctx, addr(1), 10, 0, store.OffenseWindow{})
	if err != nil {
		t.Fatalf("BotDetail: %v", err)
	}
	activity, err := f.st.Activity(ctx, 10)
	if err != nil {
		t.Fatalf("Activity: %v", err)
	}
	if len(activity) != 1 {
		t.Fatalf("Activity rows = %d, want 1", len(activity))
	}
	for name, v := range map[string]store.SessionView{
		"BotDetail": detail.Sessions[0],
		"Activity":  activity[0].Session,
	} {
		if v.ClientUUIDPrefix == nil || *v.ClientUUIDPrefix != "1a2b3c4d" {
			t.Errorf("%s ClientUUIDPrefix = %v, want 1a2b3c4d", name, v.ClientUUIDPrefix)
		}
		if v.ClientUUIDKind == nil || *v.ClientUUIDKind != "offline" {
			t.Errorf("%s ClientUUIDKind = %v, want offline", name, v.ClientUUIDKind)
		}
		assertNoFullUUID(t, name, v)
	}
}

// assertNoFullUUID fails when any string field of the view holds the full client UUID.
func assertNoFullUUID(t *testing.T, name string, v store.SessionView) {
	t.Helper()
	rv := reflect.ValueOf(v)
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Field(i)
		if f.Kind() == reflect.Pointer && !f.IsNil() {
			f = f.Elem()
		}
		if f.Kind() == reflect.String && strings.Contains(f.String(), identityUUID) {
			t.Errorf("%s field %s holds the full client UUID", name, rv.Type().Field(i).Name)
		}
	}
}

func TestBotsByAddressReturnsIdentityOfTheLatestSessionWithAUUID(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	kind := "offline"
	other := "other"
	otherUUID := "9e8d7c6b-1111-4222-8333-444455556666"
	if _, err := f.st.WriteBatch(ctx, store.Batch{Sessions: []store.SessionUpdate{
		identitySession(sessionID(1), addr(1), testTime, strPtr(identityUUID), &kind),
		// A newer session without identity must not hide the older identity.
		session(sessionID(2), addr(1), testTime.Add(time.Minute), store.StageLogin),
	}}); err != nil {
		t.Fatalf("first WriteBatch: %v", err)
	}

	rows, err := f.st.BotsByAddress(ctx, []netip.Addr{addr(1)}, store.OffenseWindow{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("BotsByAddress: %d rows, err %v", len(rows), err)
	}
	if rows[0].ClientUUIDPrefix == nil || *rows[0].ClientUUIDPrefix != "1a2b3c4d" {
		t.Errorf("ClientUUIDPrefix = %v, want 1a2b3c4d of the older session", rows[0].ClientUUIDPrefix)
	}

	if _, err := f.st.WriteBatch(ctx, store.Batch{Sessions: []store.SessionUpdate{
		identitySession(sessionID(3), addr(1), testTime.Add(2*time.Minute), strPtr(otherUUID), &other),
	}}); err != nil {
		t.Fatalf("second WriteBatch: %v", err)
	}
	rows, err = f.st.BotsByAddress(ctx, []netip.Addr{addr(1)}, store.OffenseWindow{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("BotsByAddress: %d rows, err %v", len(rows), err)
	}
	if rows[0].ClientUUIDPrefix == nil || *rows[0].ClientUUIDPrefix != "9e8d7c6b" || rows[0].ClientUUIDKind == nil || *rows[0].ClientUUIDKind != "other" {
		t.Errorf("identity = %v %v, want 9e8d7c6b other of the newest session with a UUID", rows[0].ClientUUIDPrefix, rows[0].ClientUUIDKind)
	}
}

func TestBotsByAddressReturnsNoIdentityWhenNoSessionHasAUUID(t *testing.T) {
	f := newFixture(t)
	seedTwoBots(t, f)

	rows, err := f.st.BotsByAddress(t.Context(), []netip.Addr{addr(2)}, store.OffenseWindow{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("BotsByAddress: %d rows, err %v", len(rows), err)
	}
	if rows[0].ClientUUIDPrefix != nil || rows[0].ClientUUIDKind != nil {
		t.Errorf("identity = %v %v, want nil nil", rows[0].ClientUUIDPrefix, rows[0].ClientUUIDKind)
	}
}
