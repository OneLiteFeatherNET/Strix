package ingest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// newIngester returns an ingester at the fixed time base with the leader lock held.
func newIngester(lk ingest.LokiQuerier, st store.Store, opts ingest.Options) *ingest.Ingester {
	opts.Clock = clock.NewFake(base)
	opts.Logger = quietLogger()
	return ingest.New(opts, st, lk, fixedLeader{held: true})
}

// runCycle runs one cycle and fails the test on error.
func runCycle(t *testing.T, ing *ingest.Ingester) ingest.CycleResult {
	t.Helper()
	res, err := ing.Cycle(context.Background())
	if err != nil {
		t.Fatalf("Cycle: %v", err)
	}
	return res
}

// storedPosition returns the stored position, which must exist.
func storedPosition(t *testing.T, st store.Store) time.Time {
	t.Helper()
	pos, ok, err := st.Cursor(context.Background())
	if err != nil {
		t.Fatalf("Cursor: %v", err)
	}
	if !ok {
		t.Fatal("no position is stored")
	}
	return pos
}

// storeWithPosition returns a store whose stored position is at.
func storeWithPosition(t *testing.T, at time.Time) store.Store {
	t.Helper()
	st := storetest.NewMemory()
	if _, err := st.WriteBatch(context.Background(), store.Batch{Cursor: at}); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}
	return st
}

func TestCycleQueriesTheJobSelectorWithDefaultPageLimitAndEndLag(t *testing.T) {
	lk := pages()
	runCycle(t, newIngester(lk, storetest.NewMemory(), ingest.Options{Job: "lanius"}))

	reqs := lk.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	req := reqs[0]
	if req.Query != `{job="lanius"}` {
		t.Errorf("Query = %q, want {job=\"lanius\"}", req.Query)
	}
	if req.Limit != 5000 {
		t.Errorf("Limit = %d, want 5000", req.Limit)
	}
	if want := base.Add(-10 * time.Second); !req.End.Equal(want) {
		t.Errorf("End = %v, want %v (now minus 10s)", req.End, want)
	}
}

func TestCycleStartsAtTheRetentionFloorWithoutAStoredPosition(t *testing.T) {
	lk := pages()
	runCycle(t, newIngester(lk, storetest.NewMemory(), ingest.Options{}))

	if want := base.Add(-168 * time.Hour); !lk.Requests()[0].Start.Equal(want) {
		t.Errorf("Start = %v, want %v", lk.Requests()[0].Start, want)
	}
}

func TestCycleStartsAtTheStoredPosition(t *testing.T) {
	position := ago(30 * time.Minute)
	lk := pages()
	runCycle(t, newIngester(lk, storeWithPosition(t, position), ingest.Options{}))

	if !lk.Requests()[0].Start.Equal(position) {
		t.Errorf("Start = %v, want the stored position %v", lk.Requests()[0].Start, position)
	}
}

func TestCycleClampsAnOlderStoredPositionToTheRetentionFloor(t *testing.T) {
	lk := pages()
	runCycle(t, newIngester(lk, storeWithPosition(t, ago(200*time.Hour)), ingest.Options{}))

	if want := base.Add(-168 * time.Hour); !lk.Requests()[0].Start.Equal(want) {
		t.Errorf("Start = %v, want the retention floor %v", lk.Requests()[0].Start, want)
	}
}

func TestCycleMovesThePositionToNewestLineMinusOverlapAndNeverBackwards(t *testing.T) {
	st := storetest.NewMemory()
	lk := pages(
		[]loki.Entry{line(ago(100*time.Second), ingest.EventHandshake, nil), line(ago(50*time.Second), ingest.EventChat, nil)},
		[]loki.Entry{line(ago(100*time.Second), ingest.EventChat, nil)}, // read again, older newest line
		[]loki.Entry{line(ago(20*time.Second), ingest.EventChat, nil)},
	)
	ing := newIngester(lk, st, ingest.Options{})

	steps := []struct {
		name string
		want time.Time
	}{
		{"first page", ago(110 * time.Second)},
		{"older newest line keeps the position", ago(110 * time.Second)},
		{"newer line moves it forward", ago(80 * time.Second)},
	}
	for _, step := range steps {
		runCycle(t, ing)
		if got := storedPosition(t, st); !got.Equal(step.want) {
			t.Fatalf("%s: position = %v, want %v", step.name, got, step.want)
		}
	}
}

func TestCycleKeepsThePositionAndRereadsTheSameLinesWhenAWriteFails(t *testing.T) {
	st := &recordingStore{Store: storetest.NewMemory()}
	lk := pages(
		[]loki.Entry{line(ago(100*time.Second), ingest.EventChat, nil)},
		[]loki.Entry{line(ago(50*time.Second), ingest.EventChat, nil)},
		[]loki.Entry{line(ago(50*time.Second), ingest.EventChat, nil)},
	)
	ing := newIngester(lk, st, ingest.Options{})

	runCycle(t, ing)
	before := storedPosition(t, st)

	st.writeErr = errors.New("database unreachable")
	if _, err := ing.Cycle(context.Background()); err == nil {
		t.Fatal("Cycle with a failing write returned no error")
	}
	if got := storedPosition(t, st); !got.Equal(before) {
		t.Fatalf("position after the failed write = %v, want unchanged %v", got, before)
	}

	res := runCycle(t, ing)
	reqs := lk.Requests()
	if !reqs[1].Start.Equal(reqs[2].Start) {
		t.Errorf("retry started at %v, want the same start %v as the failed cycle", reqs[2].Start, reqs[1].Start)
	}
	if res.Inserted != 1 {
		t.Errorf("retry Inserted = %d, want 1", res.Inserted)
	}
}

func TestCycleStoresLinesReadAgainOnlyOnce(t *testing.T) {
	page := []loki.Entry{line(ago(100*time.Second), ingest.EventHandshake, nil), line(ago(90*time.Second), ingest.EventChat, nil)}
	ing := newIngester(always(page), storetest.NewMemory(), ingest.Options{})

	if got := runCycle(t, ing).Inserted; got != 2 {
		t.Fatalf("first cycle Inserted = %d, want 2", got)
	}
	if got := runCycle(t, ing).Inserted; got != 0 {
		t.Errorf("overlap re-read Inserted = %d, want 0", got)
	}
}

func TestCycleStoresTwoIdenticalLinesOfOnePageOnce(t *testing.T) {
	same := line(ago(100*time.Second), ingest.EventChat, nil)
	ing := newIngester(pages([]loki.Entry{same, same}), storetest.NewMemory(), ingest.Options{})

	res := runCycle(t, ing)
	if res.Lines != 2 {
		t.Fatalf("Lines = %d, want 2", res.Lines)
	}
	if res.Inserted != 1 {
		t.Errorf("Inserted = %d, want 1", res.Inserted)
	}
}

func TestCycleKeepsThePositionWhenLokiFails(t *testing.T) {
	lk := &fakeLoki{reply: func(call int, _ loki.Request) ([]loki.Entry, error) {
		if call == 1 {
			return []loki.Entry{line(ago(100*time.Second), ingest.EventChat, nil)}, nil
		}
		return nil, errors.New("loki refused the connection")
	}}
	st := storetest.NewMemory()
	ing := newIngester(lk, st, ingest.Options{})

	runCycle(t, ing)
	before := storedPosition(t, st)

	if _, err := ing.Cycle(context.Background()); err == nil {
		t.Fatal("Cycle with a failing Loki returned no error")
	}
	if got := storedPosition(t, st); !got.Equal(before) {
		t.Errorf("position = %v, want unchanged %v", got, before)
	}
}

func TestCycleReportsMorePendingWhenTheRequestCapIsReached(t *testing.T) {
	lk := pages(
		[]loki.Entry{line(ago(100*time.Second), ingest.EventChat, nil), line(ago(90*time.Second), ingest.EventChat, nil)},
		[]loki.Entry{line(ago(80*time.Second), ingest.EventChat, nil), line(ago(70*time.Second), ingest.EventChat, nil)},
		[]loki.Entry{line(ago(60*time.Second), ingest.EventChat, nil)}, // never requested
	)
	res := runCycle(t, newIngester(lk, storetest.NewMemory(), ingest.Options{PageLimit: 2, MaxRequests: 2}))

	if !res.MorePending {
		t.Error("MorePending = false, want true: both pages were full and the cap was reached")
	}
	if res.Pages != 2 || res.Lines != 4 {
		t.Errorf("Pages, Lines = %d, %d; want 2, 4", res.Pages, res.Lines)
	}
	reqs := lk.Requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	if want := ago(90 * time.Second); !reqs[1].Start.Equal(want) {
		t.Errorf("second request Start = %v, want the newest line of the first page %v", reqs[1].Start, want)
	}
}

func TestCycleStopsAfterAPartialPage(t *testing.T) {
	lk := pages([]loki.Entry{line(ago(100*time.Second), ingest.EventChat, nil)})
	res := runCycle(t, newIngester(lk, storetest.NewMemory(), ingest.Options{PageLimit: 2}))

	if res.MorePending {
		t.Error("MorePending = true, want false after a partial page")
	}
	if n := len(lk.Requests()); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestCycleReadsNothingWithoutTheLeaderLock(t *testing.T) {
	lk := always([]loki.Entry{line(ago(100*time.Second), ingest.EventChat, nil)})
	st := storetest.NewMemory()
	ing := ingest.New(ingest.Options{Clock: clock.NewFake(base), Logger: quietLogger()}, st, lk, fixedLeader{held: false})

	res, err := ing.Cycle(context.Background())
	if err != nil {
		t.Fatalf("Cycle: %v", err)
	}
	if res.Leader {
		t.Error("Leader = true, want false")
	}
	if n := len(lk.Requests()); n != 0 {
		t.Errorf("Loki requests = %d, want 0 without the lock", n)
	}
	if _, ok, _ := st.Cursor(context.Background()); ok {
		t.Error("a position was stored without the lock")
	}
}

func TestCycleSkipsEventsOfSuppressedAddresses(t *testing.T) {
	st := storetest.NewMemory()
	if _, err := st.Suppress(context.Background(), netip.MustParseAddr(addrA), "operator request"); err != nil {
		t.Fatalf("Suppress: %v", err)
	}
	lk := pages([]loki.Entry{
		line(ago(100*time.Second), ingest.EventHandshake, nil),
		line(ago(90*time.Second), ingest.EventChat, nil),
		line(ago(80*time.Second), ingest.EventHandshake, map[string]any{ingest.AttrAddress: addrB, ingest.AttrSessionID: sessionB}),
	})
	res := runCycle(t, newIngester(lk, st, ingest.Options{}))

	if got := res.Skipped["suppressed"]; got != 2 {
		t.Errorf("Skipped[suppressed] = %d, want 2", got)
	}
	if res.Inserted != 1 {
		t.Errorf("Inserted = %d, want 1", res.Inserted)
	}
}

func TestCycleCountsSkippedLinesByReason(t *testing.T) {
	lk := pages([]loki.Entry{
		line(ago(100*time.Second), "explode", nil),
		line(ago(95*time.Second), ingest.EventChat, map[string]any{ingest.AttrAddress: "bogus"}),
		line(ago(90*time.Second), ingest.EventChat, map[string]any{ingest.AttrSessionID: "bogus"}),
		{Time: ago(85 * time.Second), Line: "not json"},
		line(ago(80*time.Second), ingest.EventChat, nil),
	})
	res := runCycle(t, newIngester(lk, storetest.NewMemory(), ingest.Options{}))

	want := map[string]int{
		ingest.ReasonUnknownEvent:   1,
		ingest.ReasonInvalidAddress: 1,
		ingest.ReasonInvalidSession: 1,
		ingest.ReasonMalformedLine:  1,
	}
	for reason, n := range want {
		if res.Skipped[reason] != n {
			t.Errorf("Skipped[%s] = %d, want %d", reason, res.Skipped[reason], n)
		}
	}
	if res.Inserted != 1 || res.Lines != 5 {
		t.Errorf("Inserted, Lines = %d, %d; want 1, 5", res.Inserted, res.Lines)
	}
}

func TestCycleSkipsNonPublicAddressAndAdvancesCursor(t *testing.T) {
	st := storetest.NewMemory()
	lk := pages([]loki.Entry{
		line(ago(100*time.Second), ingest.EventHandshake, map[string]any{ingest.AttrAddress: "127.0.0.1"}),
		line(ago(90*time.Second), ingest.EventHandshake, map[string]any{ingest.AttrAddress: "::ffff:10.0.0.7"}),
		line(ago(80*time.Second), ingest.EventHandshake, nil),
	})
	res := runCycle(t, newIngester(lk, st, ingest.Options{}))

	if got := res.Skipped[ingest.ReasonNonPublicAddress]; got != 2 {
		t.Errorf("Skipped[non_public_address] = %d, want 2", got)
	}
	if res.Inserted != 1 {
		t.Errorf("Inserted = %d, want 1: only the public line is stored", res.Inserted)
	}
	pos, ok, err := st.Cursor(context.Background())
	if err != nil || !ok {
		t.Fatalf("Cursor: ok %v, err %v", ok, err)
	}
	if want := ago(80 * time.Second).Add(-60 * time.Second); !pos.Equal(want) {
		t.Errorf("cursor = %v, want %v: the skipped lines are passed", pos, want)
	}
}

func TestCycleNeverStoresPasswordText(t *testing.T) {
	const password = "secret123"
	tests := []struct {
		name  string
		event string
		extra map[string]any
	}{
		{name: "login event", event: ingest.EventLogin, extra: map[string]any{ingest.AttrText: password}},
		{name: "login command", event: ingest.EventCommand, extra: map[string]any{ingest.AttrCommand: "login", ingest.AttrText: password}},
		{name: "l command", event: ingest.EventCommand, extra: map[string]any{ingest.AttrCommand: "l", ingest.AttrText: password}},
		{name: "register command", event: ingest.EventCommand, extra: map[string]any{ingest.AttrCommand: "register", ingest.AttrText: password}},
		{name: "reg command", event: ingest.EventCommand, extra: map[string]any{ingest.AttrCommand: "reg", ingest.AttrText: password}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := &recordingStore{Store: storetest.NewMemory()}
			runCycle(t, newIngester(pages([]loki.Entry{line(ago(100*time.Second), tt.event, tt.extra)}), st, ingest.Options{}))

			if len(st.batches) != 1 || len(st.batches[0].Events) != 1 {
				t.Fatalf("batches = %d, want one batch with one event", len(st.batches))
			}
			if st.batches[0].Events[0].Text != nil {
				t.Errorf("Text = %q, want nil", *st.batches[0].Events[0].Text)
			}
			data, err := json.Marshal(st.batches)
			if err != nil {
				t.Fatalf("marshal batches: %v", err)
			}
			if bytes.Contains(data, []byte(password)) {
				t.Error("the password appears in a stored batch")
			}
		})
	}
}

func TestCycleSessionStageIsUpdatedPerPageAndMergedByTheStore(t *testing.T) {
	st := &recordingStore{Store: storetest.NewMemory()}
	lk := pages(
		[]loki.Entry{line(ago(100*time.Second), ingest.EventPayload, map[string]any{ingest.AttrPayloadKind: "jndi"})},
		[]loki.Entry{line(ago(50*time.Second), ingest.EventHandshake, map[string]any{ingest.AttrIntent: ingest.IntentStatus})},
	)
	ing := newIngester(lk, st, ingest.Options{})
	runCycle(t, ing)
	runCycle(t, ing)

	if len(st.batches) != 2 {
		t.Fatalf("batches = %d, want 2", len(st.batches))
	}
	if got := st.batches[0].Sessions[0].Stage; got != store.StagePayload {
		t.Errorf("page 1 stage = %v, want payload", got)
	}
	if got := st.batches[1].Sessions[0].Stage; got != store.StagePing {
		t.Errorf("page 2 stage = %v, want ping (the store keeps the furthest stage)", got)
	}
	detail, ok, err := st.BotDetail(context.Background(), netip.MustParseAddr(addrA), 10, 10, store.OffenseWindow{})
	if err != nil || !ok {
		t.Fatalf("BotDetail: ok %v, err %v", ok, err)
	}
	if got := detail.Sessions[0].Stage; got != store.StagePayload {
		t.Errorf("stored session stage = %v, want payload", got)
	}
}

func TestCycleSetsEndAndDurationOnlyForASessionWithADisconnect(t *testing.T) {
	st := &recordingStore{Store: storetest.NewMemory()}
	lk := pages([]loki.Entry{
		line(ago(100*time.Second), ingest.EventHandshake, map[string]any{ingest.AttrIntent: ingest.IntentStatus}),
		line(ago(96*time.Second), ingest.EventDisconnect, map[string]any{ingest.AttrDurationMs: 4120}),
		line(ago(90*time.Second), ingest.EventHandshake, map[string]any{ingest.AttrSessionID: sessionB}),
	})
	runCycle(t, newIngester(lk, st, ingest.Options{}))

	sessions := st.batches[0].Sessions
	if len(sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(sessions))
	}
	a, b := sessions[0], sessions[1]
	if a.EndedAt == nil || !a.EndedAt.Equal(ago(96*time.Second)) {
		t.Errorf("session A EndedAt = %v, want %v", a.EndedAt, ago(96*time.Second))
	}
	if a.DurationMs == nil || *a.DurationMs != 4120 {
		t.Errorf("session A DurationMs = %v, want 4120", a.DurationMs)
	}
	if b.EndedAt != nil || b.DurationMs != nil {
		t.Errorf("session B without disconnect has EndedAt %v and DurationMs %v, want nil", b.EndedAt, b.DurationMs)
	}
}

func TestCycleStoresEndAndDurationOfASessionWhoseDisconnectHasNoAddress(t *testing.T) {
	st := storetest.NewMemory()
	lk := pages([]loki.Entry{
		line(ago(90*time.Second), ingest.EventHandshake, map[string]any{ingest.AttrIntent: ingest.IntentStatus}),
		line(ago(60*time.Second), ingest.EventDisconnect, map[string]any{ingest.AttrAddress: nil, ingest.AttrDurationMs: 1116}),
	})
	runCycle(t, newIngester(lk, st, ingest.Options{}))

	session := sessionOfAddress(t, st, addrA)
	if session.EndedAt == nil || !session.EndedAt.Equal(ago(60*time.Second)) {
		t.Errorf("session EndedAt = %v, want %v", session.EndedAt, ago(60*time.Second))
	}
	if session.DurationMs == nil || *session.DurationMs != 1116 {
		t.Errorf("session DurationMs = %v, want 1116", session.DurationMs)
	}
}

func TestCycleStoresADisconnectWithoutAddressWithTheAddressOfItsStoredSession(t *testing.T) {
	st := storetest.NewMemory()
	lk := pages(
		[]loki.Entry{line(ago(90*time.Second), ingest.EventHandshake, nil)},
		[]loki.Entry{line(ago(60*time.Second), ingest.EventDisconnect, map[string]any{ingest.AttrAddress: nil, ingest.AttrDurationMs: 1116})},
	)
	ing := newIngester(lk, st, ingest.Options{})
	runCycle(t, ing)
	res := runCycle(t, ing)

	if res.Inserted != 1 {
		t.Errorf("Inserted = %d, want 1: the disconnect takes the address of the stored session", res.Inserted)
	}
	if got := res.Skipped[ingest.ReasonOrphanSession]; got != 0 {
		t.Errorf("Skipped[orphan_session] = %d, want 0", got)
	}
	session := sessionOfAddress(t, st, addrA)
	if session.EndedAt == nil || !session.EndedAt.Equal(ago(60*time.Second)) {
		t.Errorf("session EndedAt = %v, want %v", session.EndedAt, ago(60*time.Second))
	}
	if session.DurationMs == nil || *session.DurationMs != 1116 {
		t.Errorf("session DurationMs = %v, want 1116", session.DurationMs)
	}
}

func TestCycleSkipsADisconnectOfAnUnknownSessionAsOrphan(t *testing.T) {
	st := storetest.NewMemory()
	lk := pages([]loki.Entry{
		line(ago(60*time.Second), ingest.EventDisconnect, map[string]any{
			ingest.AttrAddress:    nil,
			ingest.AttrSessionID:  sessionB,
			ingest.AttrDurationMs: 1116,
		}),
	})
	res := runCycle(t, newIngester(lk, st, ingest.Options{}))

	if got := res.Skipped[ingest.ReasonOrphanSession]; got != 1 {
		t.Errorf("Skipped[orphan_session] = %d, want 1", got)
	}
	if res.Inserted != 0 {
		t.Errorf("Inserted = %d, want 0", res.Inserted)
	}
	bots, err := st.ListBots(context.Background(), store.BotFilter{Sort: store.SortLastSeen, Limit: 10})
	if err != nil {
		t.Fatalf("ListBots: %v", err)
	}
	if len(bots) != 0 {
		t.Errorf("bots = %d, want 0: an orphan disconnect creates no session", len(bots))
	}
}

func TestCycleSkipsADisconnectWithoutAddressWhenItsPageSessionIsSuppressed(t *testing.T) {
	st := storetest.NewMemory()
	if _, err := st.Suppress(context.Background(), netip.MustParseAddr(addrB), "operator request"); err != nil {
		t.Fatalf("Suppress: %v", err)
	}
	lk := pages([]loki.Entry{
		line(ago(90*time.Second), ingest.EventHandshake, map[string]any{ingest.AttrAddress: addrB, ingest.AttrSessionID: sessionB}),
		line(ago(60*time.Second), ingest.EventDisconnect, map[string]any{
			ingest.AttrAddress:    nil,
			ingest.AttrSessionID:  sessionB,
			ingest.AttrDurationMs: 1116,
		}),
	})
	res := runCycle(t, newIngester(lk, st, ingest.Options{}))

	if got := res.Skipped[ingest.ReasonSuppressed]; got != 2 {
		t.Errorf("Skipped[suppressed] = %d, want 2: the disconnect takes the suppressed address of its page session", got)
	}
	if res.Inserted != 0 {
		t.Errorf("Inserted = %d, want 0", res.Inserted)
	}
}

// sessionOfAddress returns the first stored session of the address, newest first.
func sessionOfAddress(t *testing.T, st store.Store, address string) store.SessionView {
	t.Helper()
	detail, ok, err := st.BotDetail(context.Background(), netip.MustParseAddr(address), 10, 10, store.OffenseWindow{})
	if err != nil || !ok {
		t.Fatalf("BotDetail(%s): ok %v, err %v", address, ok, err)
	}
	if len(detail.Sessions) == 0 {
		t.Fatalf("BotDetail(%s) has no sessions", address)
	}
	return detail.Sessions[0]
}

func TestCycleStoresTheGeoDataOfEachAddress(t *testing.T) {
	st := &recordingStore{Store: storetest.NewMemory()}
	lk := pages([]loki.Entry{line(ago(100*time.Second), ingest.EventHandshake, map[string]any{
		ingest.AttrCountry: "de",
		ingest.AttrASN:     64500,
		ingest.AttrASOrg:   "Example Hosting",
	})})
	runCycle(t, newIngester(lk, st, ingest.Options{}))

	geo, ok := st.batches[0].Geo[netip.MustParseAddr(addrA)]
	if !ok {
		t.Fatal("no geo data for the address")
	}
	if geo.Country == nil || *geo.Country != "DE" {
		t.Errorf("Country = %v, want DE", geo.Country)
	}
	if geo.ASN == nil || *geo.ASN != 64500 {
		t.Errorf("ASN = %v, want 64500", geo.ASN)
	}
	if geo.ASOrg == nil || *geo.ASOrg != "Example Hosting" {
		t.Errorf("ASOrg = %v, want Example Hosting", geo.ASOrg)
	}
}

func TestCycleLogsTheBehindAlertOnceWhileBehind(t *testing.T) {
	logs := &syncBuffer{}
	st := storeWithPosition(t, ago(2*time.Hour))
	lk := pages([]loki.Entry{line(ago(90*time.Minute), ingest.EventChat, map[string]any{ingest.AttrText: "marker-text"})})
	ing := ingest.New(ingest.Options{
		Clock:  clock.NewFake(base),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	}, st, lk, fixedLeader{held: true})

	runCycle(t, ing) // reads from two hours back; the position is then still an hour and a half behind
	runCycle(t, ing)

	out := logs.String()
	if n := strings.Count(out, "ingestion is more than one hour behind"); n != 1 {
		t.Errorf("behind alert logged %d times, want 1", n)
	}
	for _, secret := range []string{"marker-text", addrA} {
		if strings.Contains(out, secret) {
			t.Errorf("log output contains %q", secret)
		}
	}
}

const (
	identityUUID      = "1a2b3c4d-1111-4222-8333-444455556666"
	identityOtherUUID = "9e8d7c6b-1111-4222-8333-444455556666"
)

func TestCycleCountsDroppedClientUUIDByReasonWithoutLoggingIt(t *testing.T) {
	logs := &syncBuffer{}
	lk := pages([]loki.Entry{line(ago(100*time.Second), ingest.EventLogin, map[string]any{
		ingest.AttrClientUUID:     "marker-not-a-uuid",
		ingest.AttrClientUUIDKind: "offline",
	})})
	ing := ingest.New(ingest.Options{
		Clock:  clock.NewFake(base),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	}, storetest.NewMemory(), lk, fixedLeader{held: true})

	res := runCycle(t, ing)
	if res.Dropped[ingest.ReasonInvalidClientUUID] != 1 {
		t.Errorf("Dropped[%s] = %d, want 1", ingest.ReasonInvalidClientUUID, res.Dropped[ingest.ReasonInvalidClientUUID])
	}
	if res.Inserted != 1 {
		t.Errorf("Inserted = %d, want the line stored", res.Inserted)
	}
	if strings.Contains(logs.String(), "marker-not-a-uuid") {
		t.Error("log output contains the dropped client UUID")
	}
}

func TestCycleKeepsTheLoginNameOfTheLastLineThatCarriesOne(t *testing.T) {
	st := storetest.NewMemory()
	lk := pages([]loki.Entry{
		line(ago(100*time.Second), ingest.EventLogin, map[string]any{ingest.AttrUsername: "steve"}),
		line(ago(90*time.Second), ingest.EventLogin, map[string]any{ingest.AttrUsername: ""}),
	})
	runCycle(t, newIngester(lk, st, ingest.Options{}))

	name := sessionOfAddress(t, st, addrA).Username
	if name == nil || *name != "" {
		t.Errorf("Username = %v, want the empty string from the later line", name)
	}
}

func TestCycleKeepsTheLoginNameWhenALaterLineHasNoName(t *testing.T) {
	st := storetest.NewMemory()
	lk := pages([]loki.Entry{
		line(ago(100*time.Second), ingest.EventLogin, map[string]any{ingest.AttrUsername: "steve"}),
		line(ago(90*time.Second), ingest.EventChat, nil),
	})
	runCycle(t, newIngester(lk, st, ingest.Options{}))

	name := sessionOfAddress(t, st, addrA).Username
	if name == nil || *name != "steve" {
		t.Errorf("Username = %v, want steve", name)
	}
}

func TestCycleKeepsClientIdentityOfALaterLineWithoutIdentity(t *testing.T) {
	st := storetest.NewMemory()
	lk := pages([]loki.Entry{
		line(ago(100*time.Second), ingest.EventLogin, map[string]any{
			ingest.AttrClientUUID:     identityUUID,
			ingest.AttrClientUUIDKind: "offline",
		}),
		line(ago(90*time.Second), ingest.EventChat, nil),
	})
	runCycle(t, newIngester(lk, st, ingest.Options{}))

	s := sessionOfAddress(t, st, addrA)
	if s.ClientUUIDPrefix == nil || *s.ClientUUIDPrefix != "1a2b3c4d" {
		t.Errorf("ClientUUIDPrefix = %v, want 1a2b3c4d", s.ClientUUIDPrefix)
	}
	if s.ClientUUIDKind == nil || *s.ClientUUIDKind != "offline" {
		t.Errorf("ClientUUIDKind = %v, want offline", s.ClientUUIDKind)
	}
}

func TestCycleReplacesClientUUIDAndKindTogetherByTheLaterLine(t *testing.T) {
	st := storetest.NewMemory()
	lk := pages([]loki.Entry{
		line(ago(100*time.Second), ingest.EventLogin, map[string]any{
			ingest.AttrClientUUID:     identityUUID,
			ingest.AttrClientUUIDKind: "offline",
		}),
		// The later line carries a UUID without a kind: the earlier kind must not survive.
		line(ago(90*time.Second), ingest.EventLogin, map[string]any{ingest.AttrClientUUID: identityOtherUUID}),
	})
	runCycle(t, newIngester(lk, st, ingest.Options{}))

	s := sessionOfAddress(t, st, addrA)
	if s.ClientUUIDPrefix == nil || *s.ClientUUIDPrefix != "9e8d7c6b" {
		t.Errorf("ClientUUIDPrefix = %v, want 9e8d7c6b", s.ClientUUIDPrefix)
	}
	if s.ClientUUIDKind != nil {
		t.Errorf("ClientUUIDKind = %q, want nil from the later line", *s.ClientUUIDKind)
	}
}
