package activity_test

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/activity"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
)

// testNow is the fixed start of every broker test. Tests move the fake clock explicitly.
var testNow = time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)

// newBroker returns a broker on a fresh fake clock with the default limits unless the test sets them.
func newBroker(t *testing.T, opts activity.Options) (*activity.Broker, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(testNow)
	opts.Clock = clk
	b := activity.NewBroker(opts)
	t.Cleanup(b.Close)
	return b, clk
}

// subscribe subscribes from addr and fails the test on error.
func subscribe(t *testing.T, b *activity.Broker, addr netip.Addr) *activity.Subscriber {
	t.Helper()
	sub, err := b.Subscribe(addr)
	if err != nil {
		t.Fatalf("Subscribe(%v) error = %v, want nil", addr, err)
	}
	t.Cleanup(sub.Close)
	return sub
}

// next receives one event. A closed channel fails the test, and a wait that would never end is cut
// off by the go test deadline, because the delivery is synchronous with the fake clock.
func next(t *testing.T, sub *activity.Subscriber) activity.Event {
	t.Helper()
	ev, ok := <-sub.Events()
	if !ok {
		t.Fatal("subscriber channel closed, want an event")
	}
	return ev
}

// nothingPending reports whether no event is waiting on sub right now.
func nothingPending(sub *activity.Subscriber) bool {
	select {
	case <-sub.Events():
		return false
	default:
		return true
	}
}

var (
	addrA = netip.MustParseAddr("203.0.113.7")
	addrB = netip.MustParseAddr("198.51.100.9")
)

func TestBrokerDeliversAChangeToEverySubscriber(t *testing.T) {
	t.Parallel()
	b, _ := newBroker(t, activity.Options{})
	first := subscribe(t, b, addrB)
	second := subscribe(t, b, addrA)

	b.Publish(addrA, []byte(`{"ip":"203.0.113.7"}`))

	for name, sub := range map[string]*activity.Subscriber{"first": first, "second": second} {
		if got := string(next(t, sub).Data); got != `{"ip":"203.0.113.7"}` {
			t.Errorf("%s subscriber got %q, want the published item", name, got)
		}
	}
}

func TestBrokerCoalescesThreeChangesWithinOneSecondIntoOneEventWithTheNewestState(t *testing.T) {
	t.Parallel()
	b, clk := newBroker(t, activity.Options{})
	sub := subscribe(t, b, addrA)

	b.Publish(addrA, []byte("first"))
	if got := string(next(t, sub).Data); got != "first" {
		t.Fatalf("first change delivered %q, want it at once", got)
	}

	clk.Advance(100 * time.Millisecond)
	b.Publish(addrA, []byte("second"))
	clk.Advance(100 * time.Millisecond)
	b.Publish(addrA, []byte("third"))
	if !nothingPending(sub) {
		t.Fatal("a change inside the same second was delivered before the second ended")
	}

	clk.Advance(time.Second)
	if got := string(next(t, sub).Data); got != "third" {
		t.Errorf("coalesced event carries %q, want the newest state %q", got, "third")
	}
	if !nothingPending(sub) {
		t.Error("coalescing sent more than one event for the burst")
	}
}

func TestBrokerKeepsOneEventPerAddressInTheSameSecond(t *testing.T) {
	t.Parallel()
	b, clk := newBroker(t, activity.Options{})
	sub := subscribe(t, b, addrA)

	b.Publish(addrA, []byte("a1"))
	b.Publish(addrB, []byte("b1"))
	if got := string(next(t, sub).Data); got != "a1" {
		t.Fatalf("first delivery = %q, want a1", got)
	}
	if got := string(next(t, sub).Data); got != "b1" {
		t.Fatalf("second delivery = %q, want b1", got)
	}

	b.Publish(addrA, []byte("a2"))
	b.Publish(addrB, []byte("b2"))
	clk.Advance(time.Second)
	got := map[string]bool{string(next(t, sub).Data): true, string(next(t, sub).Data): true}
	if !got["a2"] || !got["b2"] {
		t.Errorf("held deliveries = %v, want a2 and b2 once each", got)
	}
}

func TestBrokerDoesNotDelayAChangeThatComesAfterTheSecond(t *testing.T) {
	t.Parallel()
	b, clk := newBroker(t, activity.Options{})
	sub := subscribe(t, b, addrA)

	b.Publish(addrA, []byte("first"))
	next(t, sub)
	clk.Advance(time.Second)
	b.Publish(addrA, []byte("second"))

	if got := string(next(t, sub).Data); got != "second" {
		t.Errorf("change after the second delivered %q, want it at once", got)
	}
}

func TestBrokerDisconnectsASubscriberWhoseBufferOverflows(t *testing.T) {
	t.Parallel()
	b, _ := newBroker(t, activity.Options{})
	slow := subscribe(t, b, addrA)
	fast := subscribe(t, b, addrB)

	// Changes of distinct addresses are never coalesced, so each Publish is one event.
	const events = 65
	for i := range events {
		addr := netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)})
		b.Publish(addr, []byte{byte(i)})
		next(t, fast)
	}

	count := 0
	for range slow.Events() {
		count++
	}
	if count != 64 {
		t.Errorf("slow subscriber received %d events before its channel closed, want its buffer of 64", count)
	}
}

func TestBrokerKeepsEveryEventForOtherSubscribersWhileOneOverflows(t *testing.T) {
	t.Parallel()
	b, _ := newBroker(t, activity.Options{})
	_ = subscribe(t, b, addrA) // never read
	reader := subscribe(t, b, addrB)

	const events = 65
	received := 0
	for i := range events {
		addr := netip.AddrFrom4([4]byte{10, 1, byte(i >> 8), byte(i)})
		b.Publish(addr, []byte{byte(i)})
		next(t, reader)
		received++
	}
	if received != events {
		t.Errorf("reader received %d events, want all %d", received, events)
	}
}

func TestBrokerCloseEndsEverySubscriberAndRejectsNewOnes(t *testing.T) {
	t.Parallel()
	b, _ := newBroker(t, activity.Options{})
	first := subscribe(t, b, addrA)
	second := subscribe(t, b, addrB)

	b.Close()

	for name, sub := range map[string]*activity.Subscriber{"first": first, "second": second} {
		if _, ok := <-sub.Events(); ok {
			t.Errorf("%s subscriber channel is open after Close", name)
		}
	}
	if _, err := b.Subscribe(addrA); !errors.Is(err, activity.ErrClosed) {
		t.Errorf("Subscribe after Close error = %v, want ErrClosed", err)
	}
}

func TestBrokerCloseStreamsEndsStreamsAndKeepsAcceptingNewOnes(t *testing.T) {
	t.Parallel()
	b, _ := newBroker(t, activity.Options{})
	old := subscribe(t, b, addrA)

	b.CloseStreams()

	if _, ok := <-old.Events(); ok {
		t.Fatal("stream open before CloseStreams is still open")
	}
	fresh, err := b.Subscribe(addrA)
	if err != nil {
		t.Fatalf("Subscribe after CloseStreams error = %v, want nil", err)
	}
	t.Cleanup(fresh.Close)
	b.Publish(addrA, []byte("after"))
	if got := string(next(t, fresh).Data); got != "after" {
		t.Errorf("new stream got %q, want the change published after CloseStreams", got)
	}
}

func TestBrokerRejectsTheStreamAboveTheReplicaLimit(t *testing.T) {
	t.Parallel()
	const limit = 3
	b, _ := newBroker(t, activity.Options{MaxStreams: limit, MaxPerAddress: limit})
	for i := range limit {
		subscribe(t, b, netip.AddrFrom4([4]byte{10, 2, 0, byte(i)}))
	}

	_, err := b.Subscribe(netip.AddrFrom4([4]byte{10, 2, 0, 200}))
	if !errors.Is(err, activity.ErrFull) {
		t.Fatalf("Subscribe over the replica limit error = %v, want ErrFull", err)
	}
}

func TestBrokerFreesAReplicaSlotWhenAStreamCloses(t *testing.T) {
	t.Parallel()
	b, _ := newBroker(t, activity.Options{MaxStreams: 1, MaxPerAddress: 1})
	first, err := b.Subscribe(addrA)
	if err != nil {
		t.Fatalf("first Subscribe error = %v", err)
	}
	first.Close()

	second, err := b.Subscribe(addrB)
	if err != nil {
		t.Fatalf("Subscribe after a stream closed error = %v, want nil", err)
	}
	t.Cleanup(second.Close)
}

func TestBrokerRejectsTheFifthStreamFromOneAddress(t *testing.T) {
	t.Parallel()
	b, _ := newBroker(t, activity.Options{MaxStreams: 500, MaxPerAddress: 4})
	for range 4 {
		subscribe(t, b, addrA)
	}

	if _, err := b.Subscribe(addrA); !errors.Is(err, activity.ErrAddressFull) {
		t.Fatalf("fifth stream from one address error = %v, want ErrAddressFull", err)
	}
	if _, err := b.Subscribe(addrB); err != nil {
		t.Errorf("stream from another address error = %v, want nil", err)
	}
}

func TestBrokerFreesAnAddressSlotWhenOneOfItsStreamsCloses(t *testing.T) {
	t.Parallel()
	b, _ := newBroker(t, activity.Options{MaxStreams: 500, MaxPerAddress: 1})
	first, err := b.Subscribe(addrA)
	if err != nil {
		t.Fatalf("first Subscribe error = %v", err)
	}
	first.Close()
	first.Close() // a second close must not free a slot that is not held

	second, err := b.Subscribe(addrA)
	if err != nil {
		t.Fatalf("Subscribe after the slot was freed error = %v, want nil", err)
	}
	t.Cleanup(second.Close)
	if _, err := b.Subscribe(addrA); !errors.Is(err, activity.ErrAddressFull) {
		t.Errorf("second stream while the only slot is held error = %v, want ErrAddressFull", err)
	}
}

func TestBrokerEventIDsIncreaseAcrossDeliveries(t *testing.T) {
	t.Parallel()
	b, clk := newBroker(t, activity.Options{})
	sub := subscribe(t, b, addrA)

	var last uint64
	for i := range 5 {
		b.Publish(netip.AddrFrom4([4]byte{10, 3, 0, byte(i)}), []byte("x"))
		ev := next(t, sub)
		if ev.ID <= last {
			t.Fatalf("event %d id = %d, want more than %d", i, ev.ID, last)
		}
		last = ev.ID
		clk.Advance(time.Second)
	}
}
