// Package activity fans bot changes out to the open activity streams of one replica. A Listener
// receives the changed addresses from PostgreSQL, loads their list items and hands them to the
// Broker, which coalesces them per address, sends them to every subscriber and enforces the limits
// of the stream (bot-activity-stream spec).
package activity

import (
	"errors"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
)

// Defaults and fixed bounds of the stream (bot-activity-stream spec).
const (
	// DefaultMaxStreams is the most streams one replica holds open.
	DefaultMaxStreams = 500
	// DefaultMaxPerAddress is the most streams one client address holds open.
	DefaultMaxPerAddress = 4
	// BufferSize is the number of undelivered events a subscriber may hold. A subscriber that
	// overflows it is disconnected.
	BufferSize = 64
	// Coalesce is the shortest time between two events for one address.
	Coalesce = time.Second
)

// Errors returned by Subscribe. The HTTP handler maps ErrFull and ErrAddressFull to 429 and ErrClosed
// to 503.
var (
	ErrClosed      = errors.New("activity: broker is closed")
	ErrFull        = errors.New("activity: replica stream limit reached")
	ErrAddressFull = errors.New("activity: stream limit of the client address reached")
)

// Event is one bot list item ready to be sent. ID is strictly increasing on one broker. Data is the
// JSON of the item and is never modified after Publish.
type Event struct {
	ID   uint64
	Data []byte
}

// Options configures a Broker. Zero values take the defaults named in their comments.
type Options struct {
	Clock         clock.Clock  // default clock.System{}
	MaxStreams    int          // default DefaultMaxStreams
	MaxPerAddress int          // default DefaultMaxPerAddress
	Logger        *slog.Logger // default slog.Default()
}

// Broker sends events to the subscribers of one replica. It is safe for concurrent use.
type Broker struct {
	clk           clock.Clock
	log           *slog.Logger
	maxStreams    int
	maxPerAddress int

	mu      sync.Mutex
	closed  bool
	done    chan struct{} // closed by Close; ends the pending coalescing timers
	seq     uint64        // the last event ID; starts at the start time in milliseconds
	subs    map[*Subscriber]struct{}
	perAddr map[netip.Addr]int
	last    map[netip.Addr]time.Time // time of the last event per address
	held    map[netip.Addr][]byte    // the newest change that waits for the end of its second
}

// Subscriber receives the events of one stream. Close it when the stream ends.
type Subscriber struct {
	broker *Broker
	addr   netip.Addr
	ch     chan Event
	// removed is guarded by the broker mutex: it is set once, when the subscriber leaves the broker.
	removed bool
}

// NewBroker returns an empty broker.
func NewBroker(opts Options) *Broker {
	if opts.Clock == nil {
		opts.Clock = clock.System{}
	}
	if opts.MaxStreams <= 0 {
		opts.MaxStreams = DefaultMaxStreams
	}
	if opts.MaxPerAddress <= 0 {
		opts.MaxPerAddress = DefaultMaxPerAddress
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Broker{
		clk:           opts.Clock,
		log:           opts.Logger,
		maxStreams:    opts.MaxStreams,
		maxPerAddress: opts.MaxPerAddress,
		done:          make(chan struct{}),
		seq:           uint64(opts.Clock.Now().UnixMilli()),
		subs:          make(map[*Subscriber]struct{}),
		perAddr:       make(map[netip.Addr]int),
		last:          make(map[netip.Addr]time.Time),
		held:          make(map[netip.Addr][]byte),
	}
}

// Subscribe opens a stream for the client at addr. It fails with ErrClosed after Close, with ErrFull
// when the replica holds maxStreams streams, and with ErrAddressFull when addr holds its limit.
func (b *Broker) Subscribe(addr netip.Addr) (*Subscriber, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.closed:
		return nil, ErrClosed
	case len(b.subs) >= b.maxStreams:
		return nil, ErrFull
	case b.perAddr[addr] >= b.maxPerAddress:
		return nil, ErrAddressFull
	}
	s := &Subscriber{broker: b, addr: addr, ch: make(chan Event, BufferSize)}
	b.subs[s] = struct{}{}
	b.perAddr[addr]++
	return s, nil
}

// Events returns the channel of the stream. It is closed when the stream ends: by Close, by
// CloseStreams, by Subscriber.Close, or because the stream overflowed its buffer.
func (s *Subscriber) Events() <-chan Event {
	return s.ch
}

// Close ends the stream and frees its slots. Calling it again does nothing.
func (s *Subscriber) Close() {
	b := s.broker
	b.mu.Lock()
	defer b.mu.Unlock()
	b.removeLocked(s)
}

// Publish sends the item of the bot at addr to every subscriber, at most once per Coalesce. A change
// that comes within Coalesce of the last event for addr replaces any change still held for it and
// is sent when the second ends, so the newest state is never lost.
func (b *Broker) Publish(addr netip.Addr, data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	now := b.clk.Now()
	if last, ok := b.last[addr]; ok {
		due := last.Add(Coalesce)
		if now.Before(due) {
			if _, pending := b.held[addr]; !pending {
				timer := b.clk.After(due.Sub(now))
				go b.release(addr, timer)
			}
			b.held[addr] = data
			return
		}
	}
	b.emitLocked(addr, data, now)
}

// release sends the change held for addr when its timer fires, unless the broker closed first.
func (b *Broker) release(addr netip.Addr, timer <-chan time.Time) {
	select {
	case <-timer:
	case <-b.done:
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	data, ok := b.held[addr]
	if !ok || b.closed {
		return
	}
	delete(b.held, addr)
	b.emitLocked(addr, data, b.clk.Now())
}

// emitLocked sends one event to every subscriber. A subscriber whose buffer is full is disconnected;
// the others are not affected. Callers hold b.mu.
func (b *Broker) emitLocked(addr netip.Addr, data []byte, now time.Time) {
	b.last[addr] = now
	b.seq++
	ev := Event{ID: b.seq, Data: data}
	for s := range b.subs {
		select {
		case s.ch <- ev:
		default:
			b.log.Info("activity stream closed after buffer overflow")
			b.removeLocked(s)
		}
	}
}

// CloseStreams ends every open stream and keeps the broker open for new ones. The listener calls it
// when it loses its connection, so that clients reload the list on reconnect.
func (b *Broker) CloseStreams() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.subs {
		b.removeLocked(s)
	}
}

// Close ends every open stream and rejects new subscriptions and events. It is safe to call twice.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	close(b.done)
	for s := range b.subs {
		b.removeLocked(s)
	}
}

// removeLocked takes s out of the broker, frees its slots and closes its channel. It does nothing
// when s has already left. Callers hold b.mu.
func (b *Broker) removeLocked(s *Subscriber) {
	if s.removed {
		return
	}
	s.removed = true
	delete(b.subs, s)
	if b.perAddr[s.addr]--; b.perAddr[s.addr] <= 0 {
		delete(b.perAddr, s.addr)
	}
	close(s.ch)
}
