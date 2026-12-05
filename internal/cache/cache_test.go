package cache_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/cache"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
)

const (
	statisticsTTL = 5 * time.Minute
	botViewTTL    = 60 * time.Second
	boundedKeys   = 256
)

var (
	testStart = time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)
	errBoom   = errors.New("store unreachable")
)

// snapshot is a value that carries its own generation time, as the statistics results do.
type snapshot struct {
	GeneratedAt time.Time
	Total       int
}

func newFakeClock() *clock.Fake {
	return clock.NewFake(testStart)
}

func newCache[V any](clk clock.Clock, ttl time.Duration) *cache.Cache[V] {
	return cache.New[V](cache.Options{Clock: clk, TTL: ttl})
}

// countingFetch returns a fetch function that counts its calls and returns v and err.
func countingFetch[V any](calls *atomic.Int32, v V, err error) func(context.Context) (V, error) {
	return func(context.Context) (V, error) {
		calls.Add(1)
		return v, err
	}
}

// mustGet calls Get with a background context and fails the test on error.
func mustGet[V any](t *testing.T, c *cache.Cache[V], key string, fetch func(context.Context) (V, error)) V {
	t.Helper()
	v, err := c.Get(context.Background(), key, fetch)
	if err != nil {
		t.Fatalf("Get(%q) error = %v, want nil", key, err)
	}
	return v
}

func boundedKey(i int) string {
	return fmt.Sprintf("bot-view-%03d", i)
}

// fillBoundedCache stores boundedKeys keys in index order, each fetched once.
func fillBoundedCache(t *testing.T, c *cache.Cache[string], calls *atomic.Int32) {
	t.Helper()
	for i := range boundedKeys {
		mustGet(t, c, boundedKey(i), countingFetch(calls, "value of "+boundedKey(i), nil))
	}
}

func TestGetServesFreshValueWithoutFetching(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32
	mustGet(t, c, "7d", countingFetch(&calls, "first", nil))
	clk.Advance(time.Minute)

	got := mustGet(t, c, "7d", countingFetch(&calls, "second", nil))

	if got != "first" {
		t.Errorf("Get() = %q, want the fresh value %q", got, "first")
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("fetch was called %d times, want 1", n)
	}
}

func TestGetFetchesOnceWhenValueIsExactlyTTLOld(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32
	mustGet(t, c, "7d", countingFetch(&calls, "first", nil))
	clk.Advance(statisticsTTL)

	got := mustGet(t, c, "7d", countingFetch(&calls, "second", nil))

	if got != "second" {
		t.Errorf("Get() = %q, want the recomputed value %q", got, "second")
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("fetch was called %d times, want 2 (one initial, one after the TTL)", n)
	}
}

func TestStatisticsValueIsKeptForFiveMinutes(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32
	mustGet(t, c, "24h", countingFetch(&calls, "first", nil))
	clk.Advance(statisticsTTL - time.Second)

	got := mustGet(t, c, "24h", countingFetch(&calls, "second", nil))

	if got != "first" {
		t.Errorf("Get() = %q, want the kept value %q at 4m59s", got, "first")
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("fetch was called %d times, want 1 at 4m59s", n)
	}
}

func TestBotViewValueIsRecomputedAfterSixtySeconds(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, botViewTTL)
	var calls atomic.Int32
	mustGet(t, c, "/v1/bots?stage=login", countingFetch(&calls, "first", nil))
	clk.Advance(botViewTTL)

	got := mustGet(t, c, "/v1/bots?stage=login", countingFetch(&calls, "second", nil))

	if got != "second" {
		t.Errorf("Get() = %q, want the recomputed value %q at 60s", got, "second")
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("fetch was called %d times, want 2 at 60s", n)
	}
}

func TestConcurrentGetsDuringOneFetchShareOneFetch(t *testing.T) {
	const callers = 50
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32
	started := make(chan struct{}, callers)
	release := make(chan struct{})
	fetch := func(context.Context) (string, error) {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return "computed", nil
	}
	type outcome struct {
		value string
		err   error
	}
	outcomes := make(chan outcome, callers)
	get := func() {
		v, err := c.Get(context.Background(), "24h", fetch)
		outcomes <- outcome{value: v, err: err}
	}

	go get()
	<-started // the first fetch is in flight before the other callers arrive
	entered := make(chan struct{}, callers-1)
	for range callers - 1 {
		go func() {
			entered <- struct{}{}
			get()
		}()
	}
	for range callers - 1 {
		<-entered
	}
	close(release)

	for range callers {
		o := <-outcomes
		if o.err != nil {
			t.Errorf("a concurrent Get returned error %v, want nil", o.err)
		}
		if o.value != "computed" {
			t.Errorf("a concurrent Get returned %q, want %q", o.value, "computed")
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("fetch was called %d times for %d concurrent callers, want 1", n, callers)
	}
}

func TestCancelledCallerReturnsContextErrorWhileFetchIsInFlight(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	fetch := func(context.Context) (string, error) {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return "computed", nil
	}
	go func() { _, _ = c.Get(context.Background(), "24h", fetch) }()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Get(ctx, "24h", fetch)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("Get() error = %v, want context.Canceled while the fetch is in flight", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("fetch was called %d times, want 1: the cancelled caller must join the running fetch", n)
	}
}

func TestCallerCancellationDoesNotCancelTheFetch(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	fetchCtxErr := make(chan error, 1)
	fetch := func(ctx context.Context) (string, error) {
		started <- struct{}{}
		<-release
		fetchCtxErr <- ctx.Err()
		return "computed", nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, _ = c.Get(ctx, "24h", fetch) }()
	<-started
	cancel()
	close(release)

	if err := <-fetchCtxErr; err != nil {
		t.Fatalf("fetch context was cancelled by the caller: %v, want no error", err)
	}
}

func TestFetchRunsUnderTheConfiguredFetchTimeout(t *testing.T) {
	const timeout = 10 * time.Second
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: statisticsTTL, FetchTimeout: timeout})
	var deadline time.Time
	var hasDeadline bool
	before := time.Now()

	mustGet(t, c, "24h", func(ctx context.Context) (string, error) {
		deadline, hasDeadline = ctx.Deadline()
		return "computed", nil
	})
	after := time.Now()

	if !hasDeadline {
		t.Fatal("fetch context has no deadline, want the fetch timeout")
	}
	if deadline.Before(before.Add(timeout)) || deadline.After(after.Add(timeout)) {
		t.Errorf("fetch deadline = %v, want %v after the call started", deadline, timeout)
	}
}

func TestFailedFetchServesLastGoodValueWithItsOriginalGeneratedAt(t *testing.T) {
	clk := newFakeClock()
	c := newCache[snapshot](clk, statisticsTTL)
	var calls atomic.Int32
	good := snapshot{GeneratedAt: clk.Now(), Total: 42}
	mustGet(t, c, "30d", countingFetch(&calls, good, nil))
	clk.Advance(statisticsTTL)

	got, err := c.Get(context.Background(), "30d",
		countingFetch(&calls, snapshot{GeneratedAt: clk.Now(), Total: 0}, errBoom))

	if err != nil {
		t.Fatalf("Get() error = %v, want the last good value without error", err)
	}
	if got.Total != 42 {
		t.Errorf("Total = %d, want 42 from the last good value", got.Total)
	}
	if !got.GeneratedAt.Equal(good.GeneratedAt) {
		t.Errorf("GeneratedAt = %v, want the original %v", got.GeneratedAt, good.GeneratedAt)
	}
}

func TestFailedFetchWithoutLastGoodValueReturnsErrUnavailable(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32

	_, err := c.Get(context.Background(), "24h", countingFetch(&calls, "", errBoom))

	if !errors.Is(err, cache.ErrUnavailable) {
		t.Errorf("Get() error = %v, want an error wrapping ErrUnavailable", err)
	}
}

func TestUnavailableErrorAlsoWrapsTheFetchError(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32

	_, err := c.Get(context.Background(), "24h", countingFetch(&calls, "", errBoom))

	if !errors.Is(err, errBoom) {
		t.Errorf("Get() error = %v, want the fetch error %v kept in the chain", err, errBoom)
	}
}

func TestFailedFetchIsNotStoredAsValue(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: statisticsTTL, Backoff: 30 * time.Second})
	var calls atomic.Int32
	_, _ = c.Get(context.Background(), "24h", countingFetch(&calls, "", errBoom))
	clk.Advance(30 * time.Second)

	got, err := c.Get(context.Background(), "24h", countingFetch(&calls, "recovered", nil))

	if err != nil {
		t.Fatalf("Get() after the backoff error = %v, want nil", err)
	}
	if got != "recovered" {
		t.Errorf("Get() after the backoff = %q, want %q: the failure must not be stored", got, "recovered")
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("fetch was called %d times, want 2", n)
	}
}

func TestFailureServesStaleValueWithoutFetchingDuringBackoff(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: statisticsTTL, Backoff: 30 * time.Second})
	var calls atomic.Int32
	mustGet(t, c, "30d", countingFetch(&calls, "good", nil))
	clk.Advance(statisticsTTL)
	got := mustGet(t, c, "30d", countingFetch(&calls, "", errBoom))
	if got != "good" {
		t.Fatalf("Get() after the failed refresh = %q, want the stale value %q", got, "good")
	}

	clk.Advance(10 * time.Second)
	got = mustGet(t, c, "30d", countingFetch(&calls, "never", nil))

	if got != "good" {
		t.Errorf("Get() during the backoff = %q, want the stale value %q", got, "good")
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("fetch was called %d times, want 2: no fetch within the backoff", n)
	}
}

func TestFailureWithoutValueIsNotRetriedDuringBackoff(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: statisticsTTL, Backoff: 30 * time.Second})
	var calls atomic.Int32
	_, _ = c.Get(context.Background(), "7d", countingFetch(&calls, "", errBoom))
	clk.Advance(10 * time.Second)

	_, err := c.Get(context.Background(), "7d", countingFetch(&calls, "fresh", nil))

	if !errors.Is(err, cache.ErrUnavailable) {
		t.Errorf("Get() during the backoff error = %v, want ErrUnavailable", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("fetch was called %d times, want 1: no fetch within the backoff", n)
	}
}

func TestBackoffLastsExactlyTheConfiguredDuration(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: statisticsTTL, Backoff: 45 * time.Second})
	var calls atomic.Int32
	_, _ = c.Get(context.Background(), "7d", countingFetch(&calls, "", errBoom))
	clk.Advance(44 * time.Second)
	_, _ = c.Get(context.Background(), "7d", countingFetch(&calls, "fresh", nil))
	if n := calls.Load(); n != 1 {
		t.Fatalf("fetch was called %d times at 44s, want 1: still in backoff", n)
	}

	clk.Advance(time.Second)
	got, err := c.Get(context.Background(), "7d", countingFetch(&calls, "fresh", nil))

	if err != nil || got != "fresh" {
		t.Errorf("Get() at 45s = %q, %v, want %q, nil", got, err, "fresh")
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("fetch was called %d times, want 2 once the backoff has passed", n)
	}
}

func TestBackoffDefaultsToThirtySeconds(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: statisticsTTL})
	var calls atomic.Int32
	_, _ = c.Get(context.Background(), "24h", countingFetch(&calls, "", errBoom))
	clk.Advance(30*time.Second - time.Nanosecond)

	_, err := c.Get(context.Background(), "24h", countingFetch(&calls, "fresh", nil))
	if !errors.Is(err, cache.ErrUnavailable) {
		t.Fatalf("Get() at 29.999999999s error = %v, want ErrUnavailable: still in the default backoff", err)
	}
	clk.Advance(time.Nanosecond)
	got, err := c.Get(context.Background(), "24h", countingFetch(&calls, "fresh", nil))

	if err != nil || got != "fresh" {
		t.Errorf("Get() at 30s = %q, %v, want %q, nil", got, err, "fresh")
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("fetch was called %d times, want 2", n)
	}
}

func TestKeysAreCachedIndependently(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	ranges := []string{"24h", "7d", "30d"}
	var calls [3]atomic.Int32

	for i, r := range ranges {
		got := mustGet(t, c, r, countingFetch(&calls[i], "figures for "+r, nil))
		if got != "figures for "+r {
			t.Errorf("Get(%q) = %q, want %q", r, got, "figures for "+r)
		}
	}
	for i, r := range ranges {
		got := mustGet(t, c, r, countingFetch(&calls[i], "refetched", nil))
		if got != "figures for "+r {
			t.Errorf("second Get(%q) = %q, want the cached %q", r, got, "figures for "+r)
		}
		if n := calls[i].Load(); n != 1 {
			t.Errorf("fetch for %q was called %d times, want 1", r, n)
		}
	}
}

func TestBackoffIsTrackedPerKey(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: statisticsTTL, Backoff: 30 * time.Second})
	var failed, other atomic.Int32
	_, _ = c.Get(context.Background(), "7d", countingFetch(&failed, "", errBoom))

	got, err := c.Get(context.Background(), "24h", countingFetch(&other, "figures", nil))
	if err != nil || got != "figures" {
		t.Errorf("Get(24h) during the 7d backoff = %q, %v, want %q, nil", got, err, "figures")
	}
	_, err = c.Get(context.Background(), "7d", countingFetch(&failed, "", nil))
	if !errors.Is(err, cache.ErrUnavailable) {
		t.Errorf("Get(7d) error = %v, want ErrUnavailable: its own backoff must still hold", err)
	}
	if n := failed.Load(); n != 1 {
		t.Errorf("fetch for 7d was called %d times, want 1", n)
	}
}

func TestUncacheableErrorIsReturnedToCaller(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	fetch := func(context.Context) (string, error) {
		return "", cache.Uncacheable(errBoom)
	}

	_, err := c.Get(context.Background(), "24h", fetch)

	if !errors.Is(err, cache.ErrUncacheable) {
		t.Errorf("Get() error = %v, want an error matching ErrUncacheable", err)
	}
	if !errors.Is(err, errBoom) {
		t.Errorf("Get() error = %v, want the original error %v in the chain", err, errBoom)
	}
}

func TestUncacheableErrorIsNotStored(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32
	_, _ = c.Get(context.Background(), "24h", countingFetch(&calls, "", cache.Uncacheable(errBoom)))

	got, err := c.Get(context.Background(), "24h", countingFetch(&calls, "fresh", nil))

	if err != nil || got != "fresh" {
		t.Errorf("Get() after an uncacheable error = %q, %v, want %q, nil", got, err, "fresh")
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("fetch was called %d times, want 2: the uncacheable error must not be stored", n)
	}
}

func TestUncacheableErrorDoesNotServeStaleValue(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32
	mustGet(t, c, "24h", countingFetch(&calls, "old", nil))
	clk.Advance(statisticsTTL)

	got, err := c.Get(context.Background(), "24h", countingFetch(&calls, "", cache.Uncacheable(errBoom)))

	if !errors.Is(err, cache.ErrUncacheable) {
		t.Errorf("Get() error = %v, want the uncacheable error", err)
	}
	if got != "" {
		t.Errorf("Get() = %q, want the zero value: the stale %q must not be served", got, "old")
	}
}

func TestUncacheableErrorStartsNoBackoff(t *testing.T) {
	clk := newFakeClock()
	c := newCache[string](clk, statisticsTTL)
	var calls atomic.Int32
	mustGet(t, c, "24h", countingFetch(&calls, "old", nil))
	clk.Advance(statisticsTTL)
	_, _ = c.Get(context.Background(), "24h", countingFetch(&calls, "", cache.Uncacheable(errBoom)))

	got, err := c.Get(context.Background(), "24h", countingFetch(&calls, "fresh", nil))

	if err != nil || got != "fresh" {
		t.Errorf("Get() right after an uncacheable error = %q, %v, want %q, nil", got, err, "fresh")
	}
	if n := calls.Load(); n != 3 {
		t.Errorf("fetch was called %d times, want 3: no backoff after an uncacheable error", n)
	}
}

func TestBoundedCacheHoldsEveryKeyUpToItsLimit(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: botViewTTL, MaxKeys: boundedKeys})
	var calls atomic.Int32
	fillBoundedCache(t, c, &calls)

	for i := range boundedKeys {
		got := mustGet(t, c, boundedKey(i), countingFetch(&calls, "recomputed", nil))
		if got != "value of "+boundedKey(i) {
			t.Errorf("Get(%q) = %q, want the cached value", boundedKey(i), got)
		}
	}

	if n := calls.Load(); n != boundedKeys {
		t.Errorf("fetch was called %d times, want %d: all %d keys must still be cached", n, boundedKeys, boundedKeys)
	}
}

func TestBoundedCacheEvictsLeastRecentlyUsedKeyOnNewKey(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: botViewTTL, MaxKeys: boundedKeys})
	var calls atomic.Int32
	fillBoundedCache(t, c, &calls)
	mustGet(t, c, boundedKey(boundedKeys), countingFetch(&calls, "value of new key", nil))
	before := calls.Load()

	for i := 1; i <= boundedKeys; i++ {
		mustGet(t, c, boundedKey(i), countingFetch(&calls, "recomputed", nil))
	}
	if n := calls.Load(); n != before {
		t.Fatalf("fetch was called %d times for keys that should be cached, want 0", n-before)
	}

	mustGet(t, c, boundedKey(0), countingFetch(&calls, "recomputed", nil))
	if n := calls.Load(); n != before+1 {
		t.Errorf("least recently used key was not evicted: fetch count = %d, want %d", n, before+1)
	}
}

func TestGetCountsAsUseForEviction(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: botViewTTL, MaxKeys: boundedKeys})
	var calls atomic.Int32
	fillBoundedCache(t, c, &calls)
	mustGet(t, c, boundedKey(0), countingFetch(&calls, "recomputed", nil))
	before := calls.Load()

	mustGet(t, c, boundedKey(boundedKeys), countingFetch(&calls, "value of new key", nil))
	mustGet(t, c, boundedKey(0), countingFetch(&calls, "recomputed", nil))
	if n := calls.Load(); n != before+1 {
		t.Fatalf("recently used key was evicted: fetch count = %d, want %d", n, before+1)
	}

	mustGet(t, c, boundedKey(1), countingFetch(&calls, "recomputed", nil))
	if n := calls.Load(); n != before+2 {
		t.Errorf("fetch count = %d, want %d: key 1 should be the evicted least recently used key", n, before+2)
	}
}

func TestUnboundedCacheKeepsEveryKeyWhenMaxKeysIsZero(t *testing.T) {
	clk := newFakeClock()
	c := cache.New[string](cache.Options{Clock: clk, TTL: botViewTTL})
	var calls atomic.Int32
	for i := range 2 * boundedKeys {
		mustGet(t, c, boundedKey(i), countingFetch(&calls, "value", nil))
	}
	before := calls.Load()

	mustGet(t, c, boundedKey(0), countingFetch(&calls, "recomputed", nil))

	if n := calls.Load(); n != before {
		t.Errorf("first key was fetched again (%d extra calls): MaxKeys 0 must not evict", n-before)
	}
}

func TestNewPanicsWithoutClock(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("New with a nil Clock did not panic, want a panic because the clock is required")
		}
	}()

	cache.New[string](cache.Options{TTL: statisticsTTL})
}
