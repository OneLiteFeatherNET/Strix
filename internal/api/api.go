// Package api implements the public HTTP API of Strix (design.md, "Response contract").
//
// Every route answers GET and HEAD and nothing else. Unknown paths answer 404 and all bodies are
// JSON. The statistics and bot views are served through in-process caches (design.md, decision 3).
package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/netip"
	"path"
	"strings"
	"sync/atomic"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/activity"
	"github.com/OneLiteFeatherNET/Strix/internal/cache"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/stats"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// StatisticsBuilder computes the statistics document of one range. stats.Service satisfies it.
type StatisticsBuilder interface {
	Build(ctx context.Context, r stats.RangeSpec) (stats.Document, error)
}

// Options configures a Server.
type Options struct {
	// Store is the durable store that serves the bot views. Required.
	Store store.Store
	// Stats builds the statistics documents. Required.
	Stats StatisticsBuilder
	// Clock is the time source of the caches and of generatedAt. Nil means the system clock.
	Clock clock.Clock
	// AllowedOrigins lists the browser origins that receive Access-Control-Allow-Origin. Each
	// entry is compared with the Origin header exactly.
	AllowedOrigins []string
	// Activity is the broker of the activity stream. Nil answers the stream with 503.
	Activity *activity.Broker
	// TrustedProxies are the networks whose CF-Connecting-IP header names the client address of a
	// stream. Other peers are taken by their TCP address.
	TrustedProxies []netip.Prefix
	// RateLimit is the rate-limit configuration of the bot views. The zero value disables it.
	RateLimit RateLimitView
	// Logger receives one error line for every response that becomes 503. The line carries a fixed
	// message and the figure or endpoint name only: never an address, a query, a cursor or the text
	// of the backend error. Nil means slog.Default().
	Logger *slog.Logger
}

// Server serves the public HTTP API. Create it with New.
type Server struct {
	store   store.Store
	stats   StatisticsBuilder
	clock   clock.Clock
	log     *slog.Logger
	origins map[string]struct{}
	ready   atomic.Bool
	mux     *http.ServeMux

	activity *activity.Broker
	trusted  []netip.Prefix
	rl       RateLimitView

	statsCache *cache.Cache[stats.Document]
	// mapCache holds one map result per range (openspec add-bot-coordinates, stats-caching).
	mapCache *cache.Cache[mapBody]
	// viewCache holds the bot list, bot detail, activity and group results together, so that they
	// share one bound of botViewKeys keys (stats-caching spec).
	viewCache *cache.Cache[any]
}

// Cache lifetimes and sizes (design.md, decision 3 and the stats-caching spec).
const (
	statsTTL     = 5 * time.Minute
	botViewTTL   = 60 * time.Second
	statsKeys    = 3   // one per range
	botViewKeys  = 256 // bot list, bot detail and activity keys
	recentLimit  = 20  // sessions in a bot detail
	eventLimit   = 200 // events per session in a bot detail
	cacheStats   = "public, max-age=300"
	cacheBotView = "public, max-age=60"
	cacheNone    = "no-store"
	contentJSON  = "application/json; charset=utf-8"
)

// Fixed texts of the error bodies. They never contain request data.
const (
	msgNotFound            = "not found"
	msgMethodNotAllowed    = "method not allowed"
	msgBotNotFound         = "bot not found"
	msgInvalidAddress      = "invalid address"
	msgStatsUnavailable    = "statistics are temporarily unavailable"
	msgBotsUnavailable     = "bots are temporarily unavailable"
	msgBotUnavailable      = "bot is temporarily unavailable"
	msgActivityUnavailable = "activity is temporarily unavailable"
	msgGroupsUnavailable   = "groups are temporarily unavailable"
	msgMapUnavailable      = "map is temporarily unavailable"
)

// Fixed messages of the 503 log lines (Options.Logger).
const (
	logStatsUnavailable    = "statistics unavailable"
	logBotsUnavailable     = "bot list unavailable"
	logBotUnavailable      = "bot view unavailable"
	logActivityUnavailable = "activity unavailable"
	logGroupsUnavailable   = "group list unavailable"
	logMapUnavailable      = "map unavailable"
)

// New returns a Server for opts. It panics when Store or Stats is nil. The server is not ready until
// MarkReady is called.
func New(opts Options) *Server {
	if opts.Store == nil {
		panic("api: Options.Store is required")
	}
	if opts.Stats == nil {
		panic("api: Options.Stats is required")
	}
	clk := opts.Clock
	if clk == nil {
		clk = clock.System{}
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	origins := make(map[string]struct{}, len(opts.AllowedOrigins))
	for _, o := range opts.AllowedOrigins {
		if o != "" {
			origins[o] = struct{}{}
		}
	}

	rl := opts.RateLimit
	if rl.Lookback <= 0 {
		rl.Lookback = defaultOffenseLookback
	}
	s := &Server{
		rl:       rl,
		store:    opts.Store,
		stats:    opts.Stats,
		clock:    clk,
		log:      logger,
		origins:  origins,
		activity: opts.Activity,
		trusted:  opts.TrustedProxies,
		statsCache: cache.New[stats.Document](cache.Options{
			Clock: clk, TTL: statsTTL, MaxKeys: statsKeys,
		}),
		viewCache: cache.New[any](cache.Options{
			Clock: clk, TTL: botViewTTL, MaxKeys: botViewKeys,
		}),
		mapCache: cache.New[mapBody](cache.Options{
			Clock: clk, TTL: statsTTL, MaxKeys: mapRangeCount,
		}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/stats", s.handleStats)
	mux.HandleFunc("/v1/bots", s.handleBots)
	mux.HandleFunc("/v1/groups", s.handleGroups)
	mux.HandleFunc("/v1/bots/{ip}", s.handleBot)
	mux.HandleFunc("/v1/activity", s.handleActivity)
	mux.HandleFunc("/v1/activity/stream", s.handleActivityStream)
	mux.HandleFunc("/v1/map", s.handleMap)
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/readyz", s.handleReadyz)
	mux.HandleFunc("/", s.handleNotFound)
	s.mux = mux
	return s
}

// Handler returns the HTTP handler of the API. It sets the headers that every response carries and
// rejects paths that the router would redirect.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serve)
}

// MarkReady reports the service as ready on GET /readyz.
func (s *Server) MarkReady() {
	s.ready.Store(true)
}

// serve applies the rules of every response: Vary and the CORS allowlist. A path that is not in clean
// absolute form gets a 404 here, because the router would answer it with a redirect.
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Vary", "Origin")
	if origin := r.Header.Get("Origin"); origin != "" {
		if _, ok := s.origins[origin]; ok {
			h.Set("Access-Control-Allow-Origin", origin)
		}
	}
	if !isCleanPath(r.URL.Path) {
		writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// isCleanPath reports whether p is an absolute path in clean form. Any other path would be redirected
// by the router, and the API answers such a request with its own 404 instead.
func isCleanPath(p string) bool {
	return strings.HasPrefix(p, "/") && p == path.Clean(p)
}

// handleNotFound answers every path that no route matches.
func (s *Server) handleNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, msgNotFound)
}

// handleHealthz answers the liveness probe.
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if !allowRead(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, cacheNone, statusBody{Status: "ok"})
}

// handleReadyz answers the readiness probe: 503 until MarkReady, then 200.
func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if !allowRead(w, r) {
		return
	}
	if !s.ready.Load() {
		writeJSON(w, http.StatusServiceUnavailable, cacheNone, statusBody{Status: "not ready"})
		return
	}
	writeJSON(w, http.StatusOK, cacheNone, statusBody{Status: "ready"})
}

// generatedAt returns the current time as the generatedAt value: UTC, RFC 3339, to the second.
func (s *Server) generatedAt() string {
	return formatTime(s.clock.Now())
}

// allowRead reports whether r may be served. For any other method it writes the 405 response and
// reports false. HEAD is served like GET; net/http drops its body.
func allowRead(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	writeError(w, http.StatusMethodNotAllowed, msgMethodNotAllowed)
	return false
}

// statusBody is the body of the health endpoints.
type statusBody struct {
	Status string `json:"status"`
}

// errorBody is the body of every error response.
type errorBody struct {
	Error string `json:"error"`
}

// writeJSON writes v as the JSON body of a response with the given status and Cache-Control value.
// HTML escaping stays on, so that no bot text can ever carry markup into the body.
func writeJSON(w http.ResponseWriter, status int, cacheControl string, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		// The bodies are plain structs of strings, numbers and pointers; this cannot happen.
		w.Header().Set("Cache-Control", cacheNone)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentJSON)
	h.Set("Cache-Control", cacheControl)
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

// writeError writes the error body with a fixed text. Error responses are never cached.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, cacheNone, errorBody{Error: message})
}

// formatTime formats t as RFC 3339 in UTC, to the second.
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// formatTimePtr is formatTime for an optional time; nil stays nil.
func formatTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := formatTime(*t)
	return &s
}
