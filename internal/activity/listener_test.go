package activity

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
)

// testNow is the fixed start of every listener test.
var testNow = time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)

// fakeSource is a notification source driven by the test. Connect counts its calls and reports
// connected; Wait returns what the test sends on notes or fails with what it sends on lost.
type fakeSource struct {
	notes      chan string
	lost       chan error
	connected  chan struct{} // one value per successful Connect
	connectErr error

	mu       sync.Mutex
	connects int
	closes   int
}

func newFakeSource() *fakeSource {
	return &fakeSource{notes: make(chan string), lost: make(chan error, 4), connected: make(chan struct{}, 8)}
}

// Connect implements Source.
func (s *fakeSource) Connect(context.Context) error {
	s.mu.Lock()
	s.connects++
	s.mu.Unlock()
	if s.connectErr != nil {
		return s.connectErr
	}
	s.connected <- struct{}{}
	return nil
}

// Wait implements Source.
func (s *fakeSource) Wait(ctx context.Context) (string, error) {
	select {
	case p := <-s.notes:
		return p, nil
	case err := <-s.lost:
		return "", err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Close implements Source.
func (s *fakeSource) Close(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes++
	return nil
}

func (s *fakeSource) connectCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connects
}

// fakeLoader records the address batches it is asked for. Addresses in items have an item; the
// others are absent, as suppressed or unknown addresses are.
type fakeLoader struct {
	mu    sync.Mutex
	items map[netip.Addr][]byte
	calls [][]netip.Addr
}

// LoadBots implements Loader.
func (l *fakeLoader) LoadBots(_ context.Context, addrs []netip.Addr) (map[netip.Addr][]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, append([]netip.Addr(nil), addrs...))
	out := make(map[netip.Addr][]byte)
	for _, a := range addrs {
		if d, ok := l.items[a]; ok {
			out[a] = d
		}
	}
	return out, nil
}

func (l *fakeLoader) callSizes() []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	var sizes []int
	for _, c := range l.calls {
		sizes = append(sizes, len(c))
	}
	return sizes
}

// distinctAddrs returns n distinct addresses in 10.4.0.0/16 and 10.5.0.0/16.
func distinctAddrs(n int) []netip.Addr {
	out := make([]netip.Addr, n)
	for i := range n {
		out[i] = netip.AddrFrom4([4]byte{10, 4 + byte(i>>16), byte(i >> 8), byte(i)})
	}
	return out
}

func TestPendingKeepsEachAddressOnceInArrivalOrder(t *testing.T) {
	t.Parallel()
	var p pending
	first := netip.MustParseAddr("203.0.113.7")
	second := netip.MustParseAddr("198.51.100.9")
	for _, a := range []netip.Addr{first, second, first, first, second} {
		p.add(a)
	}
	got := p.take()
	if len(got) != 2 || got[0] != first || got[1] != second {
		t.Errorf("take() = %v, want [%v %v]", got, first, second)
	}
	if again := p.take(); len(again) != 0 {
		t.Errorf("second take() = %v, want nothing after the first", again)
	}
}

func TestDeliverLoadsChangedBotsInQueriesOfAtMostFiveHundred(t *testing.T) {
	t.Parallel()
	loader := &fakeLoader{items: map[netip.Addr][]byte{}}
	addrs := distinctAddrs(650)
	b := NewBroker(Options{Clock: clock.NewFake(testNow)})
	t.Cleanup(b.Close)
	l := NewListener(ListenerOptions{Source: newFakeSource(), Loader: loader, Broker: b, Clock: clock.NewFake(testNow)})

	if err := l.deliver(t.Context(), addrs); err != nil {
		t.Fatalf("deliver error = %v", err)
	}
	if got := loader.callSizes(); len(got) != 2 || got[0] != 500 || got[1] != 150 {
		t.Fatalf("loader call sizes = %v, want [500 150]", got)
	}
	seen := make(map[netip.Addr]int)
	for _, call := range loader.calls {
		for _, a := range call {
			seen[a]++
		}
	}
	for _, a := range addrs {
		if seen[a] != 1 {
			t.Fatalf("address %v was loaded %d times, want once", a, seen[a])
		}
	}
}

func TestDeliverSendsOnlyTheItemsTheLoaderReturns(t *testing.T) {
	t.Parallel()
	shown := netip.MustParseAddr("203.0.113.7")
	suppressed := netip.MustParseAddr("198.51.100.9")
	loader := &fakeLoader{items: map[netip.Addr][]byte{shown: []byte(`{"ip":"203.0.113.7"}`)}}
	b := NewBroker(Options{Clock: clock.NewFake(testNow)})
	t.Cleanup(b.Close)
	sub, err := b.Subscribe(shown)
	if err != nil {
		t.Fatalf("Subscribe error = %v", err)
	}
	t.Cleanup(sub.Close)
	l := NewListener(ListenerOptions{Source: newFakeSource(), Loader: loader, Broker: b, Clock: clock.NewFake(testNow)})

	if err := l.deliver(t.Context(), []netip.Addr{suppressed, shown}); err != nil {
		t.Fatalf("deliver error = %v", err)
	}
	ev := <-sub.Events()
	if string(ev.Data) != `{"ip":"203.0.113.7"}` {
		t.Errorf("event data = %q, want the loaded item", ev.Data)
	}
	select {
	case ev := <-sub.Events():
		t.Errorf("a second event %q was sent for an address with no item", ev.Data)
	default:
	}
}

// lossHarness starts a listener whose source connects once and then fails, and returns the pieces
// a test needs to observe the loss and the reconnect.
type lossHarness struct {
	src    *fakeSource
	clk    *clock.Fake
	broker *Broker
	done   chan struct{}
	cancel context.CancelFunc
}

func startListener(t *testing.T, src *fakeSource) lossHarness {
	t.Helper()
	clk := clock.NewFake(testNow)
	b := NewBroker(Options{Clock: clk})
	t.Cleanup(b.Close)
	l := NewListener(ListenerOptions{Source: src, Loader: &fakeLoader{}, Broker: b, Clock: clk})
	ctx, cancel := context.WithCancel(t.Context())
	h := lossHarness{src: src, clk: clk, broker: b, done: make(chan struct{}), cancel: cancel}
	go func() {
		defer close(h.done)
		l.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-h.done
	})
	return h
}

func TestListenerLossClosesEveryStreamAndReconnectsAfterOneSecond(t *testing.T) {
	t.Parallel()
	src := newFakeSource()
	h := startListener(t, src)
	<-src.connected
	sub, err := h.broker.Subscribe(netip.MustParseAddr("203.0.113.7"))
	if err != nil {
		t.Fatalf("Subscribe error = %v", err)
	}

	src.lost <- errors.New("connection reset")
	if _, ok := <-sub.Events(); ok {
		t.Fatal("stream is still open after the listener lost its connection")
	}

	// The session's flush timer is also waiting; the reconnect timer is the second one.
	h.clk.AwaitWaiters(2)
	h.clk.Advance(999 * time.Millisecond)
	if got := src.connectCount(); got != 1 {
		t.Fatalf("reconnected after 999ms, want the backoff of one second")
	}
	h.clk.Advance(time.Millisecond)
	<-src.connected
	if got := src.connectCount(); got != 2 {
		t.Errorf("connect count = %d after the reconnect, want 2", got)
	}
}

func TestListenerBacksOffExponentiallyWhileConnectFails(t *testing.T) {
	t.Parallel()
	src := newFakeSource()
	src.connectErr = errors.New("database restarting")
	h := startListener(t, src)

	// Failed attempts wait 1s, 2s and 4s: the connect count rises by one after each wait.
	waits := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	for i, wait := range waits {
		h.clk.AwaitWaiters(1)
		h.clk.Advance(wait - time.Millisecond)
		if got := src.connectCount(); got != i+1 {
			t.Fatalf("attempt %d ran before its %v backoff ended (connects = %d)", i+1, wait, got)
		}
		h.clk.Advance(time.Millisecond)
	}
}

func TestBackoffDoublesFromOneSecondAndStopsAtThirtySeconds(t *testing.T) {
	t.Parallel()
	tests := map[int]time.Duration{
		1: time.Second,
		2: 2 * time.Second,
		3: 4 * time.Second,
		4: 8 * time.Second,
		5: 16 * time.Second,
		6: 30 * time.Second,
		7: 30 * time.Second,
		9: 30 * time.Second,
	}
	for attempt, want := range tests {
		t.Run(fmt.Sprint(attempt), func(t *testing.T) {
			if got := backoff(attempt); got != want {
				t.Errorf("backoff(%d) = %v, want %v", attempt, got, want)
			}
		})
	}
}

func TestParsePayloadRejectsTextThatIsNotAnAddress(t *testing.T) {
	t.Parallel()
	if _, ok := parseAddress("203.0.113.7"); !ok {
		t.Error("a canonical IPv4 payload was rejected")
	}
	for _, payload := range []string{"", "not-an-address", "203.0.113.7/32 ", "203.0.113.7; DROP"} {
		if _, ok := parseAddress(payload); ok {
			t.Errorf("payload %q was accepted, want it ignored", payload)
		}
	}
}
