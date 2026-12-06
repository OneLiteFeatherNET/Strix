// Package app wires the Strix service. Serve runs the HTTP server from the start, applies the
// schema migrations with retries, wires the API, runs the ingester and the retention job, and shuts
// everything down in order. The operator command lives in suppress.go.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/activity"
	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/geo"
	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/retention"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// shutdownLimit bounds the whole shutdown: the stop of the background jobs, the release of the
// leader, the drain of in-flight requests and the close of the pool. It runs on the injected clock.
const shutdownLimit = 10 * time.Second

// Connection limits of the HTTP server: a client may take readHeaderTimeout to send its headers, and
// an idle keep-alive connection is closed after idleTimeout.
const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 60 * time.Second
)

// The migration retry waits one second after the first failure, doubles the wait per attempt and
// stops growing at migrationBackoffMax.
const (
	migrationBackoffStart = time.Second
	migrationBackoffMax   = 30 * time.Second
)

// logMigrationRetry is the fixed message of a failed migration attempt. The error text is not logged.
const logMigrationRetry = "database not ready, retrying"

// errShutdownLimit is returned when in-flight requests did not finish within shutdownLimit. The
// remaining connections were closed.
var errShutdownLimit = errors.New("shutdown: requests did not finish within ten seconds; connections were closed")

// errLeaderRelease is returned when the ingestion lock could not be released cleanly.
var errLeaderRelease = errors.New("shutdown: the ingestion lock was not released cleanly")

// Leader is the ingestion lock. postgres.Leader satisfies it. Serve calls Close exactly once, after
// the ingester has stopped.
type Leader interface {
	// Acquire reports whether this replica holds the lock after the call.
	Acquire(ctx context.Context) (bool, error)
	// Close releases the lock and its connection.
	Close(ctx context.Context) error
}

// Deps are the collaborators of Serve. cmd/strix builds them from the configuration; tests inject
// fakes. Serve takes ownership of Listener and closes it on shutdown.
type Deps struct {
	// Listener is the bound listener of the HTTP server. Required.
	Listener net.Listener
	// Store is the durable store that the API reads and the ingester and the retention job write.
	// Required.
	Store store.Store
	// Stats builds the statistics documents. Required.
	Stats api.StatisticsBuilder
	// Migrate applies the schema migrations. Serve calls it until one call returns nil, waiting
	// between failed calls on the clock. Required.
	Migrate func(ctx context.Context) error
	// Leader is the ingestion lock. Required.
	Leader Leader
	// Loki reads the honeypot's event lines. Required.
	Loki ingest.LokiQuerier
	// ClosePool closes the database pool at the end of the shutdown. Optional.
	ClosePool func()
	// Job is the Loki stream selector value. Empty means "lanius".
	Job string
	// IngestInterval is the wait between ingestion cycles. Zero means 30 seconds.
	IngestInterval time.Duration
	// AllowedOrigins is the CORS allowlist of the API.
	AllowedOrigins []string
	// Clock is the time source of every timer and timestamp. Nil means the system clock.
	Clock clock.Clock
	// Notify is the dedicated LISTEN connection that feeds the activity stream. Nil starts no
	// listener, so the stream carries no events. Optional.
	Notify activity.Source
	// StreamMax is the most activity streams one replica holds open. Zero means the default of the
	// activity package.
	StreamMax int
	// StreamMaxPerIP is the most activity streams one client address holds open. Zero means the
	// default of the activity package.
	StreamMaxPerIP int
	// TrustedProxies are the networks whose CF-Connecting-IP header names the client of a stream.
	TrustedProxies []netip.Prefix
	// Logger receives the service log. Nil means slog.Default().
	Logger *slog.Logger
	// RateLimit is the firewall integration. Nil disables it; see RateLimit.
	RateLimit *RateLimit
	// Geo looks up the approximate location of bots. Nil disables the lookup and its backfill.
	Geo geo.Locator
	// GeoBackfillBatch is the most bots one backfill cycle looks up. Zero means the default of the geo
	// package.
	GeoBackfillBatch int
}

// validate panics when a required collaborator is missing, as api.New does.
func (d Deps) validate() {
	switch {
	case d.Listener == nil:
		panic("app: Deps.Listener is required")
	case d.Store == nil:
		panic("app: Deps.Store is required")
	case d.Stats == nil:
		panic("app: Deps.Stats is required")
	case d.Migrate == nil:
		panic("app: Deps.Migrate is required")
	case d.Leader == nil:
		panic("app: Deps.Leader is required")
	case d.Loki == nil:
		panic("app: Deps.Loki is required")
	}
}

// Serve runs the service until ctx is done, then shuts it down within ten seconds. It returns nil
// after a clean stop. It returns an error when the HTTP server fails while the service runs, or
// when in-flight requests had to be cut off at the limit.
//
// From the start, the HTTP server answers /healthz with 200. Every other path answers 503 until the
// migrations have succeeded and the API is wired; then /readyz answers 200 and the API serves.
func Serve(ctx context.Context, deps Deps) error {
	deps.validate()
	s := newService(deps)
	s.startHTTP()
	runErr := s.run(ctx)
	return errors.Join(runErr, s.shutdown())
}

// service holds the state of one Serve call.
type service struct {
	deps     Deps
	clk      clock.Clock
	log      *slog.Logger
	gate     gate
	srv      *http.Server
	serveErr chan error // receives the result of srv.Serve once
	broker   *activity.Broker
	bgCancel context.CancelFunc
	bg       sync.WaitGroup // the ingester, the retention job and the activity listener
}

// newService applies the defaults of deps.
func newService(deps Deps) *service {
	s := &service{deps: deps, clk: deps.Clock, log: deps.Logger}
	if s.clk == nil {
		s.clk = clock.System{}
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.broker = activity.NewBroker(activity.Options{
		Clock:         s.clk,
		MaxStreams:    deps.StreamMax,
		MaxPerAddress: deps.StreamMaxPerIP,
		Logger:        s.log,
	})
	return s
}

// startHTTP starts serving on the listener with the starting handler. It returns at once.
func (s *service) startHTTP() {
	s.gate.set(startingHandler())
	s.srv = &http.Server{
		Handler:           s.withMetrics(&s.gate),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
	}
	s.serveErr = make(chan error, 1)
	go func() { s.serveErr <- s.srv.Serve(s.deps.Listener) }()
}

// run migrates, wires the API, starts the background jobs and waits until ctx is done. It returns
// the error of a failed HTTP server, and nil otherwise.
func (s *service) run(ctx context.Context) error {
	if err := s.awaitSchema(ctx); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	s.wire()
	s.startBackground()

	select {
	case <-ctx.Done():
		return nil
	case err := <-s.serveErr:
		return serveFailure(err)
	}
}

// awaitSchema runs the migrations until one attempt succeeds. Between failed attempts it waits on the
// clock. It returns nil when the schema is ready, and also when ctx ends first; the caller then
// shuts down. It returns an error only when the HTTP server fails in the meantime.
func (s *service) awaitSchema(ctx context.Context) error {
	for attempt := 1; ; attempt++ {
		if err := s.deps.Migrate(ctx); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return nil
		}
		wait := migrationBackoff(attempt)
		// The attempt count and the wait are logged; the error text is not, because a database
		// error can carry the connection string.
		s.log.Warn(logMigrationRetry, "attempt", attempt, slog.Duration("retry_in", wait))
		select {
		case <-ctx.Done():
			return nil
		case err := <-s.serveErr:
			return serveFailure(err)
		case <-s.clk.After(wait):
		}
	}
}

// wire builds the API and switches the server to it. Readiness follows MarkReady, which is called
// before the switch, so /readyz never answers 200 from the starting handler.
func (s *service) wire() {
	apiServer := api.New(api.Options{
		Store:          s.deps.Store,
		Stats:          s.deps.Stats,
		Clock:          s.clk,
		AllowedOrigins: s.deps.AllowedOrigins,
		Activity:       s.broker,
		TrustedProxies: s.deps.TrustedProxies,
		RateLimit:      s.deps.RateLimit.view(),
		Logger:         s.log,
	})
	apiServer.MarkReady()
	s.gate.set(apiServer.Handler())
	s.log.Info("ready")
}

// startBackground starts the ingester and the retention job. Both run until the background context
// is cancelled in shutdown.
func (s *service) startBackground() {
	ctx, cancel := context.WithCancel(context.Background())
	s.bgCancel = cancel

	ingester := ingest.New(ingest.Options{
		Job:      s.deps.Job,
		Interval: s.deps.IngestInterval,
		Clock:    s.clk,
		Logger:   s.log,
		Geo:      s.deps.Geo,
	}, s.deps.Store, s.deps.Loki, s.deps.Leader)
	sweeper := &retention.Job{Store: s.deps.Store, Clock: s.clk, Logger: s.log}

	s.bg.Add(2)
	go func() {
		defer s.bg.Done()
		if err := ingester.Run(ctx); err != nil {
			s.log.Error("ingestion stopped with an error")
		}
	}()
	go func() {
		defer s.bg.Done()
		if err := sweeper.Run(ctx); err != nil {
			s.log.Error("retention stopped with an error")
		}
	}()

	if rl := s.deps.RateLimit; rl != nil {
		reconciler := rl.reconciler(s.clk, s.deps.Leader, s.log)
		s.bg.Add(1)
		go func() {
			defer s.bg.Done()
			if err := reconciler.Run(ctx, rl.pollInterval()); err != nil {
				s.log.Error("rate-limit reconciliation stopped with an error")
			}
		}()
	}

	if s.deps.Geo != nil {
		backfill := &geo.Backfill{
			Store:    s.deps.Store,
			Locator:  s.deps.Geo,
			Leader:   s.deps.Leader,
			Batch:    s.deps.GeoBackfillBatch,
			Interval: s.deps.IngestInterval,
			Clock:    s.clk,
			Logger:   s.log,
		}
		s.bg.Add(1)
		go func() {
			defer s.bg.Done()
			if err := backfill.Run(ctx); err != nil {
				s.log.Error("coordinate backfill stopped with an error")
			}
		}()
	}

	if s.deps.Notify != nil {
		listener := activity.NewListener(activity.ListenerOptions{
			Source: s.deps.Notify,
			Loader: api.NewBotLoader(s.deps.Store, s.clk, s.deps.RateLimit.view()),
			Broker: s.broker,
			Clock:  s.clk,
			Logger: s.log,
		})
		s.bg.Add(1)
		go func() {
			defer s.bg.Done()
			listener.Run(ctx)
		}()
	}
}

// shutdown stops the service in this order: the ingester and the retention job, the leader lock,
// the HTTP server, the pool. The whole sequence shares one limit of shutdownLimit on the injected
// clock. Every step runs even when an earlier one fails or the limit has passed.
func (s *service) shutdown() error {
	s.log.Info("shutting down")
	// The streams end first, so that their handlers return before the HTTP server waits for them.
	s.broker.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-s.clk.After(shutdownLimit):
			cancel()
		case <-ctx.Done():
		}
	}()

	if s.bgCancel != nil {
		s.bgCancel()
	}
	s.waitBackground(ctx)

	var leaderErr error
	if err := s.deps.Leader.Close(ctx); err != nil {
		s.log.Error("releasing the ingestion lock failed")
		leaderErr = errLeaderRelease
	}

	var httpErr error
	if err := s.srv.Shutdown(ctx); err != nil {
		s.srv.Close()
		httpErr = errShutdownLimit
	}

	if s.deps.ClosePool != nil {
		s.deps.ClosePool()
	}
	s.log.Info("stopped")
	return errors.Join(leaderErr, httpErr)
}

// waitBackground waits until the ingester and the retention job have returned, or until ctx ends.
func (s *service) waitBackground(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.bg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// serveFailure maps the result of srv.Serve to the error that Serve returns while it runs.
func serveFailure(err error) error {
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fmt.Errorf("http server stopped: %w", err)
}

// migrationBackoff returns the wait after failed migration attempt number attempt: one second,
// doubled per attempt, at most thirty seconds.
func migrationBackoff(attempt int) time.Duration {
	d := migrationBackoffStart
	for n := 1; n < attempt && d < migrationBackoffMax; n++ {
		d *= 2
	}
	return min(d, migrationBackoffMax)
}

// gate sends each request to the handler of the current phase: the starting handler until the
// schema is migrated, then the API. It is set before the server starts, so ServeHTTP never sees a
// nil handler.
type gate struct {
	current atomic.Pointer[http.Handler]
}

// set makes h the handler of every later request.
func (g *gate) set(h http.Handler) {
	g.current.Store(&h)
}

// ServeHTTP implements http.Handler.
func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	(*g.current.Load()).ServeHTTP(w, r)
}

// startingHandler answers while the schema is being migrated: liveness is 200, readiness and every
// other path are 503. No statistics or bot data is served from an unmigrated schema.
func startingHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/healthz" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			writeStarting(w, http.StatusOK, `{"status":"ok"}`)
		case r.URL.Path == "/readyz":
			writeStarting(w, http.StatusServiceUnavailable, `{"status":"not ready"}`)
		default:
			writeStarting(w, http.StatusServiceUnavailable, `{"error":"service is starting"}`)
		}
	})
}

// writeStarting writes a fixed JSON body with the given status. Responses are never cached.
func writeStarting(w http.ResponseWriter, status int, body string) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body+"\n")
}
