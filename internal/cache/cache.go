// Package cache is a generic, in-process cache with one entry per key.
//
// A value is fresh for Options.TTL after it was fetched. An expired value is
// refreshed by one fetch at a time per key: concurrent callers wait for that
// fetch and share its result. A failed fetch serves the last good value, or
// ErrUnavailable when there is none, and no new fetch starts for that key
// until Options.Backoff has passed. Failures and results marked with
// Uncacheable are never stored as values.
package cache

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
)

const (
	defaultBackoff      = 30 * time.Second
	defaultFetchTimeout = 10 * time.Second
)

// ErrUnavailable is wrapped by the error Get returns when a fetch failed and
// no value has ever been stored for the key. The error also wraps the fetch
// error, so its text is meant for logs and must not be sent to clients.
var ErrUnavailable = errors.New("cache: value unavailable")

// ErrUncacheable is matched by errors.Is for every error wrapped with
// Uncacheable. Get returns such errors to its callers without storing them.
var ErrUncacheable = errors.New("cache: uncacheable result")

// Options configures a Cache.
type Options struct {
	// Clock is the time source for freshness and backoff. It is required.
	Clock clock.Clock
	// TTL is how long a fetched value stays fresh. A value that is exactly
	// TTL old is expired.
	TTL time.Duration
	// MaxKeys bounds the number of keys. When a new key would exceed it, the
	// least recently used key is evicted. Zero or a negative value means
	// unbounded.
	MaxKeys int
	// Backoff is how long after a failed fetch no new fetch starts for the
	// same key. Zero or a negative value means 30 seconds.
	Backoff time.Duration
	// FetchTimeout bounds one fetch. Zero or a negative value means 10 seconds.
	FetchTimeout time.Duration
}

// Cache is a per-key cache of values of type V. It is safe for concurrent use.
type Cache[V any] struct {
	opts Options

	mu      sync.Mutex
	entries map[string]*entry[V]
	order   *list.List // keys, most recently used first
}

// entry holds the state of one key. Its fields are guarded by Cache.mu.
type entry[V any] struct {
	elem *list.Element

	value     V
	hasValue  bool
	fetchedAt time.Time

	failed   bool
	failedAt time.Time
	cause    error

	call *call[V] // the fetch in flight, or nil
}

// call is one fetch shared by all callers that wait for it.
type call[V any] struct {
	done  chan struct{} // closed when value and err are set
	value V
	err   error
}

// New returns an empty Cache. It panics if opts.Clock is nil.
func New[V any](opts Options) *Cache[V] {
	if opts.Clock == nil {
		panic("cache: Options.Clock is required")
	}
	if opts.Backoff <= 0 {
		opts.Backoff = defaultBackoff
	}
	if opts.FetchTimeout <= 0 {
		opts.FetchTimeout = defaultFetchTimeout
	}
	return &Cache[V]{
		opts:    opts,
		entries: make(map[string]*entry[V]),
		order:   list.New(),
	}
}

// Get returns the value for key.
//
// A fresh value is returned without calling fetch. Otherwise the first caller
// for the key starts fetch, and every concurrent caller waits for that one
// fetch and receives its result; fetch is not called again for the key until
// it returns, unless the key was evicted (see Options.MaxKeys) in between. fetch
// runs with the first caller's values and without its cancellation, bounded by
// Options.FetchTimeout. A caller whose ctx ends while it waits gets ctx.Err(),
// and the fetch continues for the others.
//
// If fetch fails with a plain error, Get returns the last good value with a
// nil error, or ErrUnavailable if there is none. During Options.Backoff after
// a failure, Get does not call fetch and answers the same way.
//
// An error wrapped with Uncacheable is returned as it is, never stored, never
// replaced by a stale value, and not followed by a backoff.
func (c *Cache[V]) Get(ctx context.Context, key string, fetch func(ctx context.Context) (V, error)) (V, error) {
	var zero V

	c.mu.Lock()
	e := c.entryLocked(key)
	now := c.opts.Clock.Now()
	if e.hasValue && now.Sub(e.fetchedAt) < c.opts.TTL {
		v := e.value
		c.mu.Unlock()
		return v, nil
	}

	cl := e.call
	if cl == nil {
		if e.failed && now.Before(e.failedAt.Add(c.opts.Backoff)) {
			v, err := e.fallback()
			c.mu.Unlock()
			return v, err
		}
		cl = &call[V]{done: make(chan struct{})}
		e.call = cl
		go c.run(ctx, e, cl, fetch)
	}
	c.mu.Unlock()

	select {
	case <-cl.done:
		return cl.value, cl.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// run performs one fetch for e and settles the call. It runs in its own
// goroutine so that the caller's cancellation cannot abort it.
func (c *Cache[V]) run(ctx context.Context, e *entry[V], cl *call[V], fetch func(ctx context.Context) (V, error)) {
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.opts.FetchTimeout)
	defer cancel()
	v, err := callFetch(fctx, fetch)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.settleLocked(e, cl, v, err)
	close(cl.done)
}

// settleLocked records the outcome of a fetch on e and sets the result the
// waiters of cl receive. An entry evicted while its fetch ran is settled too,
// but it is no longer reachable, so nothing is stored for the key.
func (c *Cache[V]) settleLocked(e *entry[V], cl *call[V], v V, err error) {
	e.call = nil
	switch {
	case err == nil:
		e.value, e.hasValue, e.fetchedAt = v, true, c.opts.Clock.Now()
		e.failed, e.failedAt, e.cause = false, time.Time{}, nil
		cl.value = v
	case errors.Is(err, ErrUncacheable):
		cl.err = err
	default:
		e.failed, e.failedAt, e.cause = true, c.opts.Clock.Now(), err
		cl.value, cl.err = e.fallback()
	}
}

// fallback is the answer for a key whose fetch failed: the last good value,
// or ErrUnavailable wrapping the cause when no value was ever stored.
func (e *entry[V]) fallback() (V, error) {
	if e.hasValue {
		return e.value, nil
	}
	var zero V
	return zero, fmt.Errorf("%w: %w", ErrUnavailable, e.cause)
}

// entryLocked returns the entry for key, creating it if needed, and marks it
// as most recently used. A new key beyond MaxKeys evicts the least recently
// used key.
func (c *Cache[V]) entryLocked(key string) *entry[V] {
	if e, ok := c.entries[key]; ok {
		c.order.MoveToFront(e.elem)
		return e
	}
	e := &entry[V]{}
	e.elem = c.order.PushFront(key)
	c.entries[key] = e
	if c.opts.MaxKeys > 0 {
		for c.order.Len() > c.opts.MaxKeys {
			oldest := c.order.Back()
			c.order.Remove(oldest)
			delete(c.entries, oldest.Value.(string))
		}
	}
	return e
}

// callFetch runs fetch and turns a panic into an error, so that a failing
// fetch cannot leave its waiters blocked.
func callFetch[V any](ctx context.Context, fetch func(ctx context.Context) (V, error)) (v V, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("cache: fetch panicked: %v", r)
		}
	}()
	return fetch(ctx)
}

// Uncacheable marks err as a result that Get must not store. Get returns the
// marked error to its callers, never stores it, never serves a stale value in
// its place and starts no backoff. Callers test for the mark with
// errors.Is(err, ErrUncacheable). The original error stays in the chain, so
// errors.Is and errors.As still find it. Uncacheable(nil) returns nil.
func Uncacheable(err error) error {
	if err == nil {
		return nil
	}
	return &uncacheableError{err: err}
}

type uncacheableError struct {
	err error
}

func (e *uncacheableError) Error() string { return e.err.Error() }

func (e *uncacheableError) Unwrap() error { return e.err }

func (e *uncacheableError) Is(target error) bool { return target == ErrUncacheable }
