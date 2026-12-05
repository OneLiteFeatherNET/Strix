package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// gatedMigrations returns a migration function that reports its entry on entered and returns nil
// once release is closed, or ctx.Err() when the service stops first.
func gatedMigrations(entered chan<- struct{}, release <-chan struct{}) func(context.Context, int) error {
	return func(ctx context.Context, _ int) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// requireReady waits until the service has wired its API, which happens right before the first
// ingestion cycle starts and so before its first clock wait.
func requireReady(t *testing.T, r *running) {
	t.Helper()
	awaitWait(t, r.clk, 30*time.Second)
	if got := r.status("/readyz"); got != http.StatusOK {
		t.Fatalf("GET /readyz after start-up = %d, want 200", got)
	}
}

func TestHealthzAnswers200WhileMigrationsAreStillRunning(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	r := start(t, fixture{migrate: gatedMigrations(entered, release)})
	<-entered

	if got := r.status("/healthz"); got != http.StatusOK {
		t.Errorf("GET /healthz during migrations = %d, want 200", got)
	}
	close(release)
}

func TestReadyzAnswers503UntilMigrationsSucceed(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	r := start(t, fixture{migrate: gatedMigrations(entered, release)})
	<-entered

	if got := r.status("/readyz"); got != http.StatusServiceUnavailable {
		t.Errorf("GET /readyz during migrations = %d, want 503", got)
	}
	close(release)
	requireReady(t, r)
}

func TestDataEndpointsAre503BeforeMigrationsSucceed(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	r := start(t, fixture{migrate: gatedMigrations(entered, release)})
	<-entered

	for _, path := range []string{"/v1/stats", "/v1/bots", "/v1/bots/198.51.100.20", "/v1/activity"} {
		if got := r.status(path); got != http.StatusServiceUnavailable {
			t.Errorf("GET %s before migrations = %d, want 503: no data is served from an unmigrated schema", path, got)
		}
	}
	close(release)
}

func TestMigrationIsRetriedWithBackoffOnTheInjectedClock(t *testing.T) {
	failure := errors.New("connection refused")
	r := start(t, fixture{migrate: func(_ context.Context, attempt int) error {
		if attempt <= 2 {
			return failure
		}
		return nil
	}})

	awaitWait(t, r.clk, time.Second)
	r.clk.Advance(time.Second)
	awaitWait(t, r.clk, 2*time.Second)
	r.clk.Advance(2 * time.Second)

	requireReady(t, r)
	if got := r.migrations.Load(); got != 3 {
		t.Errorf("migration attempts = %d, want 3", got)
	}
}

func TestMigrationRetryLogsFixedMessageWithoutErrorText(t *testing.T) {
	const secret = "hunter2-dsn-password"
	failure := errors.New("dial postgres://strix:" + secret + "@db.internal:5432: connection refused")
	r := start(t, fixture{migrate: func(_ context.Context, attempt int) error {
		if attempt == 1 {
			return failure
		}
		return nil
	}})

	awaitWait(t, r.clk, time.Second)
	r.clk.Advance(time.Second)
	requireReady(t, r)

	retries := recordsWithMessage(t, r.logs.String(), "database not ready, retrying")
	if len(retries) != 1 {
		t.Fatalf("retry log lines = %d, want 1: %s", len(retries), r.logs.String())
	}
	if got := retries[0]["attempt"]; got != float64(1) {
		t.Errorf("attempt = %v, want 1", got)
	}
	if strings.Contains(r.logs.String(), secret) || strings.Contains(r.logs.String(), "connection refused") {
		t.Errorf("retry log carries the error text: %s", r.logs.String())
	}
}

func TestServeReturnsNilWhenStoppedBeforeMigrationsSucceed(t *testing.T) {
	entered := make(chan struct{}, 1)
	never := make(chan struct{})
	defer close(never)
	r := start(t, fixture{migrate: gatedMigrations(entered, never)})
	<-entered

	r.cancel()

	if err := r.wait(); err != nil {
		t.Errorf("Serve error = %v, want nil for a stop during migrations", err)
	}
	if got := r.leader.closes.Load(); got != 1 {
		t.Errorf("leader Close calls = %d, want 1", got)
	}
	if got := r.pools.Load(); got != 1 {
		t.Errorf("pool Close calls = %d, want 1", got)
	}
}

func TestShutdownLetsInFlightRequestFinishWith200(t *testing.T) {
	stats := newBlockingStats(t)
	r := start(t, fixture{stats: stats})
	requireReady(t, r)

	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := r.client.Get(r.url + "/v1/stats?range=7d")
		if err != nil {
			done <- result{err: err}
			return
		}
		resp.Body.Close()
		done <- result{code: resp.StatusCode}
	}()
	<-stats.entered

	r.cancel()
	awaitWait(t, r.clk, shutdownLimit)
	stats.unblock()

	got := <-done
	if got.err != nil || got.code != http.StatusOK {
		t.Errorf("in-flight request = (%d, %v), want (200, nil)", got.code, got.err)
	}
	if err := r.wait(); err != nil {
		t.Errorf("Serve error = %v, want nil after a clean shutdown", err)
	}
}

func TestShutdownStopsAcceptingConnections(t *testing.T) {
	r := start(t, fixture{})
	requireReady(t, r)

	r.cancel()
	if err := r.wait(); err != nil {
		t.Fatalf("Serve error = %v, want nil", err)
	}

	conn, err := net.Dial("tcp", r.addr)
	if err == nil {
		conn.Close()
		t.Error("a new connection was accepted after shutdown")
	}
}

func TestShutdownReleasesLeaderExactlyOnce(t *testing.T) {
	r := start(t, fixture{})
	requireReady(t, r)

	r.cancel()
	if err := r.wait(); err != nil {
		t.Fatalf("Serve error = %v, want nil", err)
	}

	if got := r.leader.closes.Load(); got != 1 {
		t.Errorf("leader Close calls = %d, want 1", got)
	}
}

func TestShutdownClosesPoolExactlyOnce(t *testing.T) {
	r := start(t, fixture{})
	requireReady(t, r)

	r.cancel()
	if err := r.wait(); err != nil {
		t.Fatalf("Serve error = %v, want nil", err)
	}

	if got := r.pools.Load(); got != 1 {
		t.Errorf("pool Close calls = %d, want 1", got)
	}
}

func TestShutdownReleasesLeaderOnlyAfterTheIngesterStopped(t *testing.T) {
	hold := make(chan struct{})
	lokiFake := &fakeLoki{hold: hold, entered: make(chan struct{}, 1)}
	leader := &fakeLeader{held: true, busy: &lokiFake.busy}
	r := start(t, fixture{loki: lokiFake, leader: leader})
	<-lokiFake.entered

	r.cancel()
	awaitWait(t, r.clk, 10*time.Second)
	close(hold)

	if err := r.wait(); err != nil {
		t.Fatalf("Serve error = %v, want nil", err)
	}
	if leader.closedWhileBusy.Load() {
		t.Error("the ingestion lock was released while the ingester was still querying Loki")
	}
}

func TestShutdownCompletesWithinTenSecondsOfTheInjectedClock(t *testing.T) {
	stats := newBlockingStats(t)
	r := start(t, fixture{stats: stats})
	requireReady(t, r)
	go func() {
		// The request never completes before the limit: the builder is held until cleanup.
		_, _ = r.client.Get(r.url + "/v1/stats?range=7d")
	}()
	<-stats.entered

	r.cancel()
	awaitWait(t, r.clk, 10*time.Second)

	r.clk.Advance(9 * time.Second)
	select {
	case <-r.finished:
		t.Fatal("Serve returned 9 seconds into shutdown while a request was still in flight")
	default:
	}

	r.clk.Advance(time.Second)
	err := r.wait()
	if !errors.Is(err, errShutdownLimit) {
		t.Errorf("Serve error = %v, want errShutdownLimit after the ten-second limit", err)
	}
	if got := r.pools.Load(); got != 1 {
		t.Errorf("pool Close calls = %d, want 1 after the limit", got)
	}
}

func TestShutdownLogsStoppedWithoutErrorWhenNothingIsInFlight(t *testing.T) {
	r := start(t, fixture{})
	requireReady(t, r)

	r.cancel()

	if err := r.wait(); err != nil {
		t.Errorf("Serve error = %v, want nil", err)
	}
	if !strings.Contains(r.logs.String(), `"msg":"stopped"`) {
		t.Errorf("no stopped log line after shutdown: %s", r.logs.String())
	}
}
