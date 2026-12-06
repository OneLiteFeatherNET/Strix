package app

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/ratelimit"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// RateLimit is the firewall integration of the service. Deps.RateLimit nil disables it: no firewall
// call is made and the views report the disabled values.
type RateLimit struct {
	// Firewall is the alias utility of the firewall. Required when the integration is enabled.
	Firewall ratelimit.Firewall
	// Ledger is the write side of the offenses. Required when the integration is enabled.
	Ledger store.OffenseLedger
	// Policy is the ban schedule and its lookback.
	Policy store.BanPolicy
	// Interval is the pause between two polls. Zero means 60 seconds.
	Interval time.Duration
	// Metrics counts the firewall calls. Optional.
	Metrics *ratelimit.Metrics
}

// defaultPollInterval is the poll interval when RateLimit.Interval is zero.
const defaultPollInterval = 60 * time.Second

// view returns the API view of the integration: enabled, with the lookback of its policy.
func (r *RateLimit) view() api.RateLimitView {
	if r == nil {
		return api.RateLimitView{}
	}
	return api.RateLimitView{Enabled: true, Lookback: r.Policy.Lookback}
}

// reconciler returns the reconciler of the integration, on the clock of the service.
func (r *RateLimit) reconciler(clk clock.Clock, leader ratelimit.Leader, log *slog.Logger) *ratelimit.Reconciler {
	return &ratelimit.Reconciler{
		Firewall: r.Firewall,
		Ledger:   r.Ledger,
		Leader:   leader,
		Policy:   r.Policy,
		Clock:    clk,
		Logger:   log,
		Metrics:  r.Metrics,
	}
}

// pollInterval returns the configured interval or the default.
func (r *RateLimit) pollInterval() time.Duration {
	if r.Interval <= 0 {
		return defaultPollInterval
	}
	return r.Interval
}

// metricsHandler serves GET /metrics in the Prometheus text format. sources reads the number of
// rate-limited sources; when it fails the scrape answers 503 and no partial output is written.
func metricsHandler(m *ratelimit.Metrics, sources func(context.Context) (int64, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeStarting(w, http.StatusMethodNotAllowed, `{"error":"method not allowed"}`)
			return
		}
		n, err := sources(r.Context())
		if err != nil {
			writeStarting(w, http.StatusServiceUnavailable, `{"error":"metrics unavailable"}`)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_ = m.WriteText(w, n)
		}
	})
}

// withMetrics answers GET /metrics on the internal listener before the other handlers see the
// request. The public router never registers the path.
func (s *service) withMetrics(next http.Handler) http.Handler {
	metrics := metricsHandler(s.metricsSource(), s.rateLimitedSources)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metrics" {
			metrics.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// metricsSource returns the counters of the integration; nil when it is disabled.
func (s *service) metricsSource() *ratelimit.Metrics {
	if s.deps.RateLimit == nil {
		return nil
	}
	return s.deps.RateLimit.Metrics
}

// rateLimitedSources counts the active bans of the store at the service clock. It is zero while the
// integration is disabled, without a store call.
func (s *service) rateLimitedSources(ctx context.Context) (int64, error) {
	if s.deps.RateLimit == nil {
		return 0, nil
	}
	return s.deps.Store.RateLimitedSources(ctx, s.clk.Now())
}
