package storetest

import (
	"context"
	"net/netip"
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// TestMemoryPassesContract runs the shared contract suite against the in-memory store.
func TestMemoryPassesContract(t *testing.T) {
	RunContract(t, func(*testing.T) store.Store { return NewMemory() })
}

// TestMemoryRejectsEventOfUnknownSessionAndWritesNothing checks that a batch with an event whose
// session is neither stored nor part of the batch fails, and that nothing of the batch is kept.
func TestMemoryRejectsEventOfUnknownSessionAndWritesNothing(t *testing.T) {
	s := NewMemory()
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")

	_, err := s.WriteBatch(context.Background(), store.Batch{
		Sessions: []store.SessionUpdate{newSessionUpdate(uuidOf(1), ip, now, store.StagePing)},
		Events:   []store.Event{newEvent(uuidOf(2), ip, now, ingest.EventHandshake)},
		Cursor:   now,
	})
	if err == nil {
		t.Fatal("WriteBatch with an event of an unknown session: error is nil, want an error")
	}
	if _, ok, err := s.Cursor(context.Background()); err != nil || ok {
		t.Errorf("Cursor after a rejected batch: ok = %v, err = %v, want absent", ok, err)
	}
	if rows := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 10}); len(rows) != 0 {
		t.Errorf("ListBots after a rejected batch returned %d rows, want 0", len(rows))
	}
}

// TestMemoryRetainRejectsChunkBelowOne checks that a chunk size below one is an error, because it
// would never delete anything.
func TestMemoryRetainRejectsChunkBelowOne(t *testing.T) {
	_, err := NewMemory().Retain(context.Background(), fixtureNow(), 0)
	if err == nil {
		t.Error("Retain with chunk 0: error is nil, want an error")
	}
}

// TestMemoryReturnsCopiesOfStoredRows checks that changing a returned row does not change the store.
func TestMemoryReturnsCopiesOfStoredRows(t *testing.T) {
	s := NewMemory()
	now := fixtureNow()
	ip := netip.MustParseAddr("192.0.2.10")
	name, country := "alpha", "DE"
	su := newSessionUpdate(uuidOf(1), ip, now, store.StagePing)
	su.Username = &name
	mustWrite(t, s, store.Batch{
		Sessions: []store.SessionUpdate{su},
		Events:   []store.Event{newEvent(uuidOf(1), ip, now, ingest.EventHandshake)},
		Geo:      map[netip.Addr]store.Geo{ip: {Country: &country}},
	})

	first := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 10})
	mustLen(t, "rows", len(first), 1)
	mustLen(t, "usernames", len(first[0].Usernames), 1)
	first[0].Usernames[0] = "mallory"
	*first[0].Country = "XX"

	again := mustList(t, s, store.BotFilter{Sort: store.SortLastSeen, Limit: 10})
	mustLen(t, "rows", len(again), 1)
	wantStrings(t, "usernames after the caller changed its copy", again[0].Usernames, []string{"alpha"})
	wantStringPtr(t, "country after the caller changed its copy", again[0].Country, "DE")
}
