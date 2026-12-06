package ratelimit

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/opnsense"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// testStart is the fake clock's start. Every poll of a test happens at a known time.
var testStart = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

// fakeFirewall imitates the alias utility of OPNsense with a mutable table. It records every request
// and answers add and delete with the status of its mode.
type fakeFirewall struct {
	mu        sync.Mutex
	table     []string // addresses in insertion order
	listCode  int      // HTTP status of list answers; zero means 200
	listBody  string   // replaces the list answer when set
	addStatus string   // status answer of add; empty means done
	delStatus string   // status answer of delete; empty means done
	addCode   int      // HTTP status of add answers; zero means 200
	delCode   int      // HTTP status of delete answers; zero means 200
	requests  []string // "METHOD path address" per request
}

func (f *fakeFirewall) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/firewall/alias_util/list/"):
		f.requests = append(f.requests, "GET list")
		if f.listCode != 0 {
			w.WriteHeader(f.listCode)
			_, _ = io.WriteString(w, `{}`)
			return
		}
		if f.listBody != "" {
			_, _ = io.WriteString(w, f.listBody)
			return
		}
		var rows []string
		for _, a := range f.table {
			rows = append(rows, `{"ip":"`+a+`"}`)
		}
		_, _ = io.WriteString(w, `{"total":`+strconv.Itoa(len(rows))+`,"rows":[`+strings.Join(rows, ",")+`]}`)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/firewall/alias_util/add/"):
		addr := r.PostFormValue("address")
		f.requests = append(f.requests, "POST add "+addr)
		if f.addCode != 0 {
			w.WriteHeader(f.addCode)
			_, _ = io.WriteString(w, `{}`)
			return
		}
		if f.addStatus == "" {
			f.table = appendUnique(f.table, addr)
			_, _ = io.WriteString(w, `{"status":"done"}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":"`+f.addStatus+`"}`)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/firewall/alias_util/delete/"):
		addr := r.PostFormValue("address")
		f.requests = append(f.requests, "POST delete "+addr)
		if f.delCode != 0 {
			w.WriteHeader(f.delCode)
			_, _ = io.WriteString(w, `{}`)
			return
		}
		if f.delStatus == "" {
			f.table = removeValue(f.table, addr)
			_, _ = io.WriteString(w, `{"status":"done"}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":"`+f.delStatus+`"}`)
	default:
		f.requests = append(f.requests, "UNEXPECTED "+r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeFirewall) set(addrs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.table = append([]string(nil), addrs...)
}

func (f *fakeFirewall) listed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.table...)
}

func (f *fakeFirewall) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func (f *fakeFirewall) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

// fakeLedger keeps the offenses in memory and applies the policy with the same rules as the store.
type fakeLedger struct {
	mu        sync.Mutex
	policy    store.BanPolicy
	offenses  []store.Offense
	applies   int
	openErr   error
	applyErr  error
	nextID    int64
	openCalls int
}

func (l *fakeLedger) OpenOffenses(_ context.Context) ([]store.Offense, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.openCalls++
	if l.openErr != nil {
		return nil, l.openErr
	}
	var out []store.Offense
	for _, o := range l.offenses {
		if o.ReleasedAt == nil {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IP.Less(out[j].IP) })
	return out, nil
}

func (l *fakeLedger) ApplyOffenses(_ context.Context, c store.OffenseChanges) ([]store.Offense, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.applyErr != nil {
		return nil, l.applyErr
	}
	l.applies++
	var created []store.Offense
	for _, op := range c.Opens {
		var prior []time.Time
		for _, o := range l.offenses {
			if o.IP == op.IP {
				prior = append(prior, o.DetectedAt)
			}
		}
		n := c.Policy.NumberAt(prior, op.DetectedAt)
		length := c.Policy.Duration(n)
		if op.Fixed > 0 {
			length = op.Fixed
		}
		l.nextID++
		o := store.Offense{ID: l.nextID, IP: op.IP, DetectedAt: op.DetectedAt, OffenseNumber: n, BanUntil: op.DetectedAt.Add(length)}
		l.offenses = append(l.offenses, o)
		created = append(created, o)
	}
	for _, rel := range c.Releases {
		for i := range l.offenses {
			if l.offenses[i].IP == rel.IP && l.offenses[i].ReleasedAt == nil {
				at := rel.At
				by := rel.By
				l.offenses[i].ReleasedAt = &at
				l.offenses[i].ReleasedBy = &by
			}
		}
	}
	return created, nil
}

func (l *fakeLedger) all() []store.Offense {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]store.Offense(nil), l.offenses...)
}

func (l *fakeLedger) seed(o store.Offense) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.nextID++
	o.ID = l.nextID
	l.offenses = append(l.offenses, o)
}

// fakeLeader answers Acquire from a script: each call takes the next value, the last one repeats.
type fakeLeader struct {
	mu     sync.Mutex
	script []bool
	calls  int
}

func (l *fakeLeader) Acquire(_ context.Context) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if len(l.script) == 0 {
		return true, nil
	}
	v := l.script[0]
	if len(l.script) > 1 {
		l.script = l.script[1:]
	}
	return v, nil
}

// rig is one reconciler wired to the fakes of this file.
type rig struct {
	fw      *fakeFirewall
	ledger  *fakeLedger
	leader  *fakeLeader
	clk     *clock.Fake
	metrics *Metrics
	rec     *Reconciler
}

func newRig(t *testing.T) *rig {
	t.Helper()
	fw := &fakeFirewall{}
	srv := httptest.NewServer(fw)
	t.Cleanup(srv.Close)
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := opnsense.New(opnsense.Config{BaseURL: base, Alias: "lanius_abuse", APIKey: "key", APISecret: "secret-value"})
	if err != nil {
		t.Fatal(err)
	}
	policy := store.BanPolicy{
		Durations: []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour, 168 * time.Hour, 720 * time.Hour},
		Lookback:  720 * time.Hour,
	}
	r := &rig{
		fw:      fw,
		ledger:  &fakeLedger{policy: policy},
		leader:  &fakeLeader{script: []bool{true}},
		clk:     clock.NewFake(testStart),
		metrics: &Metrics{},
	}
	r.rec = &Reconciler{
		Firewall: client,
		Ledger:   r.ledger,
		Leader:   r.leader,
		Policy:   policy,
		Clock:    r.clk,
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Metrics:  r.metrics,
	}
	return r
}

func (r *rig) cycle(t *testing.T) {
	t.Helper()
	if err := r.rec.Cycle(context.Background()); err != nil {
		t.Fatalf("Cycle: %v", err)
	}
}

func ipOf(s string) netip.Addr { return netip.MustParseAddr(s) }

func wantRequests(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("requests = %q, want %q", got, want)
	}
}

func wantOneOpenOffense(t *testing.T, l *fakeLedger, addr string, number int, detected time.Time, until time.Time) {
	t.Helper()
	var open []store.Offense
	for _, o := range l.all() {
		if o.ReleasedAt == nil && o.IP == ipOf(addr) {
			open = append(open, o)
		}
	}
	if len(open) != 1 {
		t.Fatalf("open offenses of %s = %d, want 1", addr, len(open))
	}
	o := open[0]
	if o.OffenseNumber != number || !o.DetectedAt.Equal(detected) || !o.BanUntil.Equal(until) {
		t.Errorf("offense of %s = number %d detected %v until %v, want number %d detected %v until %v",
			addr, o.OffenseNumber, o.DetectedAt, o.BanUntil, number, detected, until)
	}
}

func TestNewAddressGetsOffenseOneAtPollTime(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7")

	r.cycle(t)

	wantOneOpenOffense(t, r.ledger, "203.0.113.7", 1, testStart, testStart.Add(time.Hour))
	wantRequests(t, r.fw.log(), "GET list")
}

func TestActiveOffenseThatIsStillListedGetsNoNewOffenseAndNoRequest(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7")
	r.ledger.seed(store.Offense{IP: ipOf("203.0.113.7"), DetectedAt: testStart.Add(-time.Minute), OffenseNumber: 1, BanUntil: testStart.Add(time.Hour)})

	r.cycle(t)

	if n := len(r.ledger.all()); n != 1 {
		t.Errorf("offenses = %d, want 1 (no new offense)", n)
	}
	wantRequests(t, r.fw.log(), "GET list")
}

func TestExpiredListedOffenseIsDeletedAndReleasedByExpiry(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7")
	r.ledger.seed(store.Offense{IP: ipOf("203.0.113.7"), DetectedAt: testStart.Add(-2 * time.Hour), OffenseNumber: 1, BanUntil: testStart.Add(-time.Minute)})

	r.cycle(t)

	wantRequests(t, r.fw.log(), "GET list", "POST delete 203.0.113.7")
	o := r.ledger.all()[0]
	if o.ReleasedAt == nil || !o.ReleasedAt.Equal(testStart) || o.ReleasedBy == nil || *o.ReleasedBy != store.ReleasedByExpiry {
		t.Errorf("released = %v by %v, want %v by expiry", o.ReleasedAt, o.ReleasedBy, testStart)
	}
	if got := r.fw.listed(); len(got) != 0 {
		t.Errorf("table = %v, want empty after the delete", got)
	}
}

func TestExpiredUnlistedOffenseIsReleasedWithoutRemovalCall(t *testing.T) {
	r := newRig(t)
	r.ledger.seed(store.Offense{IP: ipOf("203.0.113.7"), DetectedAt: testStart.Add(-2 * time.Hour), OffenseNumber: 1, BanUntil: testStart.Add(-time.Minute)})

	r.cycle(t)

	wantRequests(t, r.fw.log(), "GET list")
	if o := r.ledger.all()[0]; o.ReleasedAt == nil || *o.ReleasedBy != store.ReleasedByExpiry {
		t.Errorf("offense not released by expiry: %+v", o)
	}
}

func TestFailedRemovalKeepsOffenseOpenAndAddressListed(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7")
	r.fw.delStatus = "failed"
	r.ledger.seed(store.Offense{IP: ipOf("203.0.113.7"), DetectedAt: testStart.Add(-2 * time.Hour), OffenseNumber: 1, BanUntil: testStart.Add(-time.Minute)})

	r.cycle(t)

	if o := r.ledger.all()[0]; o.ReleasedAt != nil {
		t.Errorf("offense released after a failed delete: %+v", o)
	}
	if got := r.fw.listed(); len(got) != 1 {
		t.Errorf("table = %v, want the address still listed (fail closed)", got)
	}
	if n := r.metrics.removalCount(false); n != 1 {
		t.Errorf("removal errors = %d, want 1", n)
	}
}

func TestRemovalIsRetriedAfterRecovery(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7")
	r.fw.delStatus = "failed"
	r.ledger.seed(store.Offense{IP: ipOf("203.0.113.7"), DetectedAt: testStart.Add(-2 * time.Hour), OffenseNumber: 1, BanUntil: testStart.Add(-time.Minute)})
	r.cycle(t)

	r.fw.mu.Lock()
	r.fw.delStatus = ""
	r.fw.mu.Unlock()
	r.fw.reset()
	r.cycle(t)

	wantRequests(t, r.fw.log(), "GET list", "POST delete 203.0.113.7")
	if o := r.ledger.all()[0]; o.ReleasedAt == nil || *o.ReleasedBy != store.ReleasedByExpiry {
		t.Errorf("offense not released after recovery: %+v", o)
	}
}

func TestFailedPollChangesNothing(t *testing.T) {
	r := newRig(t)
	r.ledger.seed(store.Offense{IP: ipOf("203.0.113.7"), DetectedAt: testStart.Add(-2 * time.Hour), OffenseNumber: 1, BanUntil: testStart.Add(-time.Minute)})
	r.ledger.seed(store.Offense{IP: ipOf("198.51.100.9"), DetectedAt: testStart.Add(-time.Minute), OffenseNumber: 1, BanUntil: testStart.Add(time.Hour)})
	r.fw.listCode = http.StatusInternalServerError
	before := r.ledger.all()

	if err := r.rec.Cycle(context.Background()); err == nil {
		t.Fatal("Cycle with a failed poll returned no error")
	}

	wantRequests(t, r.fw.log(), "GET list")
	if after := r.ledger.all(); len(after) != len(before) || after[0].ReleasedAt != nil || after[1].ReleasedAt != nil {
		t.Errorf("offenses changed after a failed poll: before %v after %v", before, after)
	}
	if n := r.metrics.pollCount(false); n != 1 {
		t.Errorf("poll errors = %d, want 1", n)
	}
}

func TestUnparsablePollChangesNothing(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7")
	r.fw.listBody = `<html>error</html>`

	if err := r.rec.Cycle(context.Background()); err == nil {
		t.Fatal("Cycle with an unparsable poll returned no error")
	}

	if n := len(r.ledger.all()); n != 0 {
		t.Errorf("offenses = %d, want none after an unparsable poll", n)
	}
	wantRequests(t, r.fw.log(), "GET list")
}

func TestReloadThatClearedAnActiveBanReAddsIt(t *testing.T) {
	r := newRig(t)
	r.ledger.seed(store.Offense{IP: ipOf("203.0.113.7"), DetectedAt: testStart.Add(-time.Minute), OffenseNumber: 1, BanUntil: testStart.Add(time.Hour)})

	r.cycle(t)

	wantRequests(t, r.fw.log(), "GET list", "POST add 203.0.113.7")
	if got := r.fw.listed(); len(got) != 1 || got[0] != "203.0.113.7" {
		t.Errorf("table = %v, want the address added back", got)
	}
	if o := r.ledger.all()[0]; o.ReleasedAt != nil {
		t.Errorf("re-added ban was released: %+v", o)
	}
	if n := r.metrics.readdCount(true); n != 1 {
		t.Errorf("successful re-adds = %d, want 1", n)
	}
	if n := r.metrics.notEnforcedCount(); n != 0 {
		t.Errorf("bans not enforced = %d, want 0", n)
	}
}

func TestFailedReAddKeepsOffenseOpenAndRetriesNextCycle(t *testing.T) {
	r := newRig(t)
	r.ledger.seed(store.Offense{IP: ipOf("203.0.113.7"), DetectedAt: testStart.Add(-time.Minute), OffenseNumber: 1, BanUntil: testStart.Add(time.Hour)})
	r.fw.addStatus = "failed"

	r.cycle(t)

	wantRequests(t, r.fw.log(), "GET list", "POST add 203.0.113.7")
	if o := r.ledger.all()[0]; o.ReleasedAt != nil {
		t.Errorf("offense released after a failed re-add: %+v", o)
	}
	if n := r.metrics.readdCount(false); n != 1 {
		t.Errorf("re-add errors = %d, want 1", n)
	}
	if n := r.metrics.notEnforcedCount(); n != 1 {
		t.Errorf("bans not enforced = %d, want 1", n)
	}

	r.fw.mu.Lock()
	r.fw.addStatus = ""
	r.fw.mu.Unlock()
	r.fw.reset()
	r.cycle(t)

	wantRequests(t, r.fw.log(), "GET list", "POST add 203.0.113.7")
	if n := r.metrics.notEnforcedCount(); n != 0 {
		t.Errorf("bans not enforced after the retry = %d, want 0", n)
	}
}

func TestFirstRunRecordsEveryListedAddressAsOffenseOne(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7", "198.51.100.9")

	r.cycle(t)

	wantOneOpenOffense(t, r.ledger, "203.0.113.7", 1, testStart, testStart.Add(time.Hour))
	wantOneOpenOffense(t, r.ledger, "198.51.100.9", 1, testStart, testStart.Add(time.Hour))
}

func TestNetworkEntryGetsNoOffense(t *testing.T) {
	r := newRig(t)
	r.fw.listBody = `{"total":2,"rows":[{"ip":"203.0.113.0/24"},{"ip":"198.51.100.9"}]}`

	r.cycle(t)

	all := r.ledger.all()
	if len(all) != 1 || all[0].IP != ipOf("198.51.100.9") {
		t.Errorf("offenses = %+v, want only 198.51.100.9", all)
	}
}

func TestSuppressedAddressStillGetsItsRemovalAfterExpiry(t *testing.T) {
	// Suppression lives in the store and hides the address from public reads only. The ban mechanics
	// do not look at it, so the removal is the same as for any other address.
	r := newRig(t)
	r.fw.set("198.51.100.9")
	r.ledger.seed(store.Offense{IP: ipOf("198.51.100.9"), DetectedAt: testStart.Add(-2 * time.Hour), OffenseNumber: 1, BanUntil: testStart.Add(-time.Minute)})

	r.cycle(t)

	wantRequests(t, r.fw.log(), "GET list", "POST delete 198.51.100.9")
}

func TestStandbyReplicaSendsNoRequestAndWritesNothing(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7")
	r.leader.script = []bool{false}

	r.cycle(t)

	if got := r.fw.log(); len(got) != 0 {
		t.Errorf("requests = %q, want none on a standby replica", got)
	}
	if n := len(r.ledger.all()); n != 0 {
		t.Errorf("offenses = %d, want none on a standby replica", n)
	}
}

func TestLosingTheLockBeforeWritingWritesNothing(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7")
	// Held at the start of the cycle, lost before the writes.
	r.leader.script = []bool{true, false}

	r.cycle(t)

	if n := len(r.ledger.all()); n != 0 {
		t.Errorf("offenses = %d, want none after the lock was lost", n)
	}
	if r.ledger.applies != 0 {
		t.Errorf("writes = %d, want none after the lock was lost", r.ledger.applies)
	}
}

func TestRunPollsOncePerIntervalOnTheInjectedClock(t *testing.T) {
	r := newRig(t)
	r.fw.set()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.rec.Run(ctx, time.Minute) }()

	r.clk.AwaitWaiters(1)
	r.clk.Advance(59 * time.Second)
	if got := countLists(r.fw.log()); got != 0 {
		t.Fatalf("polls before the first interval = %d, want 0", got)
	}
	r.clk.Advance(time.Second)
	waitForPolls(t, r, 1)
	r.clk.AwaitWaiters(1)
	r.clk.Advance(time.Minute)
	waitForPolls(t, r, 2)

	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run: %v", err)
	}
}

func TestFullRunContainsOnlyListAddAndDeletePathsWithValidAddresses(t *testing.T) {
	r := newRig(t)
	r.fw.set("203.0.113.7")
	r.ledger.seed(store.Offense{IP: ipOf("198.51.100.9"), DetectedAt: testStart.Add(-2 * time.Hour), OffenseNumber: 1, BanUntil: testStart.Add(-time.Minute)})
	r.ledger.seed(store.Offense{IP: ipOf("192.0.2.4"), DetectedAt: testStart.Add(-time.Minute), OffenseNumber: 1, BanUntil: testStart.Add(time.Hour)})
	r.fw.set("203.0.113.7", "198.51.100.9") // 192.0.2.4 is gone: re-add

	r.cycle(t)

	for _, line := range r.fw.log() {
		parts := strings.Fields(line)
		switch {
		case line == "GET list":
		case len(parts) == 3 && parts[0] == "POST" && (parts[1] == "add" || parts[1] == "delete"):
			if _, err := netip.ParseAddr(parts[2]); err != nil {
				t.Errorf("request %q carries no valid address", line)
			}
		default:
			t.Errorf("unexpected request %q", line)
		}
	}
}

func countLists(reqs []string) int {
	n := 0
	for _, r := range reqs {
		if r == "GET list" {
			n++
		}
	}
	return n
}

// waitForPolls waits until the fake server has received n list requests. The clock is fake, so this
// only waits for the goroutine that runs the cycle to reach the server.
func waitForPolls(t *testing.T, r *rig, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for countLists(r.fw.log()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("list requests = %d, want %d", countLists(r.fw.log()), n)
		}
		runtime.Gosched()
	}
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func removeValue(list []string, v string) []string {
	out := list[:0]
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}
