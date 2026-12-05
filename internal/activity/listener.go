package activity

import (
	"context"
	"log/slog"
	"net/netip"
	"slices"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
)

// Defaults of the listener (activity-stream-fan-out spec).
const (
	// flushEvery is the cycle in which notified addresses are collected and loaded together.
	flushEvery = 250 * time.Millisecond
	// loadChunk is the most addresses one bot-list query loads.
	loadChunk = 500
	// maxBackoff caps the wait between two attempts to reconnect the listener.
	maxBackoff = 30 * time.Second
)

// Source delivers the notifications of one dedicated LISTEN connection. The PostgreSQL
// implementation lives in internal/store/postgres.
type Source interface {
	// Connect opens the connection and runs LISTEN.
	Connect(ctx context.Context) error
	// Wait blocks until a notification arrives, the context ends or the connection fails. It returns
	// the payload of the notification.
	Wait(ctx context.Context) (string, error)
	// Close closes the connection. Wait must have returned before Close is called.
	Close(ctx context.Context) error
}

// Loader reads the current list items of the bots at addrs, in one query. Addresses that are
// suppressed or have no session have no entry in the result.
type Loader interface {
	LoadBots(ctx context.Context, addrs []netip.Addr) (map[netip.Addr][]byte, error)
}

// ListenerOptions configures a Listener. Source, Loader and Broker are required.
type ListenerOptions struct {
	Source Source
	Loader Loader
	Broker *Broker
	Clock  clock.Clock  // default clock.System{}
	Logger *slog.Logger // default slog.Default()
}

// Listener turns the notifications of the ingester into events: it collects the addresses for one
// flush cycle, loads their items and publishes them on the broker. It reconnects when the
// connection is lost and closes the streams of the replica meanwhile.
type Listener struct {
	src    Source
	loader Loader
	broker *Broker
	clk    clock.Clock
	log    *slog.Logger
}

// NewListener returns a listener for opts.
func NewListener(opts ListenerOptions) *Listener {
	if opts.Clock == nil {
		opts.Clock = clock.System{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Listener{src: opts.Source, loader: opts.Loader, broker: opts.Broker, clk: opts.Clock, log: opts.Logger}
}

// Run listens until ctx ends. After a lost connection it closes every stream of the replica and
// waits backoff(attempt) before it connects again.
func (l *Listener) Run(ctx context.Context) {
	attempt := 0
	for ctx.Err() == nil {
		// The error is not logged: a driver error can carry the connection string.
		connected, _ := l.session(ctx)
		if ctx.Err() != nil {
			return
		}
		// The streams are closed, so that clients reload the list. Notifications sent during the gap
		// are not replayed.
		l.broker.CloseStreams()
		if connected {
			attempt = 0
		}
		attempt++
		wait := backoff(attempt)
		l.log.Warn("activity listener lost its connection", "retry_in", wait)
		select {
		case <-ctx.Done():
			return
		case <-l.clk.After(wait):
		}
	}
}

// session runs one connection until it fails or ctx ends. It reports whether the connection was
// established. A reader goroutine waits for notifications; this loop collects them and flushes them
// on the clock.
func (l *Listener) session(ctx context.Context) (bool, error) {
	if err := l.src.Connect(ctx); err != nil {
		return false, err
	}
	l.log.Info("activity listener connected")

	readCtx, cancel := context.WithCancel(ctx)
	notes := make(chan string)
	failed := make(chan error, 1)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			payload, err := l.src.Wait(readCtx)
			if err != nil {
				failed <- err
				return
			}
			select {
			case notes <- payload:
			case <-readCtx.Done():
				return
			}
		}
	}()
	defer func() {
		cancel()
		<-readerDone
		_ = l.src.Close(context.Background())
	}()

	var batch pending
	flush := l.clk.After(flushEvery)
	for {
		select {
		case payload := <-notes:
			if addr, ok := parseAddress(payload); ok {
				batch.add(addr)
			}
		case <-flush:
			if addrs := batch.take(); len(addrs) > 0 {
				if err := l.deliver(ctx, addrs); err != nil {
					// The list endpoint stays the source of truth; the next change of these bots
					// is sent when it happens.
					l.log.Error("activity load failed", "addresses", len(addrs))
				}
			}
			flush = l.clk.After(flushEvery)
		case err := <-failed:
			return true, err
		case <-ctx.Done():
			return true, nil
		}
	}
}

// deliver loads the items of addrs, at most loadChunk per query, and publishes each one that the
// loader returned.
func (l *Listener) deliver(ctx context.Context, addrs []netip.Addr) error {
	for chunk := range slices.Chunk(addrs, loadChunk) {
		items, err := l.loader.LoadBots(ctx, chunk)
		if err != nil {
			return err
		}
		for _, addr := range chunk {
			if data, ok := items[addr]; ok {
				l.broker.Publish(addr, data)
			}
		}
	}
	return nil
}

// pending collects the distinct addresses of one flush cycle in arrival order.
type pending struct {
	seen  map[netip.Addr]struct{}
	order []netip.Addr
}

// add records addr unless it is already waiting.
func (p *pending) add(addr netip.Addr) {
	if p.seen == nil {
		p.seen = make(map[netip.Addr]struct{})
	}
	if _, ok := p.seen[addr]; ok {
		return
	}
	p.seen[addr] = struct{}{}
	p.order = append(p.order, addr)
}

// take returns the waiting addresses and empties the collection.
func (p *pending) take() []netip.Addr {
	out := p.order
	p.seen = nil
	p.order = nil
	return out
}

// parseAddress reads the payload of a notification. Only a canonical address is accepted.
func parseAddress(payload string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(payload)
	if err != nil || addr.String() != payload {
		return netip.Addr{}, false
	}
	return addr, true
}

// backoff returns the wait after the failed attempt number attempt: one second, doubled per attempt,
// at most thirty seconds.
func backoff(attempt int) time.Duration {
	d := time.Second
	for n := 1; n < attempt && d < maxBackoff; n++ {
		d *= 2
	}
	return min(d, maxBackoff)
}
