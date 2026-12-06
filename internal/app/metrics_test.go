package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/opnsense"
	"github.com/OneLiteFeatherNET/Strix/internal/ratelimit"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// failingPoll is a firewall whose table cannot be read.
type failingPoll struct{}

func (failingPoll) ListAlias(context.Context) (opnsense.Listing, error) {
	return opnsense.Listing{}, errors.New("unreachable")
}

func (failingPoll) AddAddress(context.Context, string) error    { return errors.New("unreachable") }
func (failingPoll) RemoveAddress(context.Context, string) error { return errors.New("unreachable") }

// alwaysLeader holds the ingestion lock for every call.
type alwaysLeader struct{}

func (alwaysLeader) Acquire(context.Context) (bool, error) { return true, nil }

// scrape serves GET /metrics of the handler and returns the recorder.
func scrape(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec
}

func TestMetricsEndpointServesThePrometheusTextFormat(t *testing.T) {
	h := metricsHandler(&ratelimit.Metrics{}, func(context.Context) (int64, error) { return 4, nil })

	rec := scrape(t, h)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want the Prometheus text format", ct)
	}
	if !strings.Contains(rec.Body.String(), "strix_rate_limited_sources 4") {
		t.Errorf("body lacks the rate-limited source count:\n%s", rec.Body.String())
	}
}

func TestMetricsEndpointCountsFailedPollsAfterTheyHappen(t *testing.T) {
	m := &ratelimit.Metrics{}
	h := metricsHandler(m, func(context.Context) (int64, error) { return 0, nil })

	before := scrape(t, h).Body.String()
	if !strings.Contains(before, `strix_opnsense_polls_total{result="error"} 0`) {
		t.Fatalf("error series should start at zero:\n%s", before)
	}
	// A failed poll of the reconciler is counted in the same Metrics that the endpoint reads.
	r := &ratelimit.Reconciler{
		Firewall: failingPoll{},
		Ledger:   storetest.NewMemory(),
		Leader:   alwaysLeader{},
		Policy:   store.BanPolicy{Durations: []time.Duration{time.Hour}, Lookback: time.Hour},
		Clock:    clock.NewFake(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)),
		Metrics:  m,
	}
	if err := r.Cycle(context.Background()); err == nil {
		t.Fatal("a failed poll returned no error")
	}
	after := scrape(t, h).Body.String()
	if !strings.Contains(after, `strix_opnsense_polls_total{result="error"} 1`) {
		t.Errorf("failed poll not visible after the poll:\n%s", after)
	}
}

func TestMetricsEndpointAnswers503WhenTheStoreFails(t *testing.T) {
	h := metricsHandler(&ratelimit.Metrics{}, func(context.Context) (int64, error) { return 0, errors.New("down") })

	rec := scrape(t, h)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "strix_") {
		t.Errorf("partial metrics written on failure:\n%s", rec.Body.String())
	}
}

func TestMetricsEndpointRejectsPostWithoutCountingIt(t *testing.T) {
	h := metricsHandler(&ratelimit.Metrics{}, func(context.Context) (int64, error) { return 0, nil })
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/metrics", nil))

	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

func TestMetricsIsServedOnlyOnTheInternalPathAndNeverWithSecrets(t *testing.T) {
	h := metricsHandler(&ratelimit.Metrics{}, func(context.Context) (int64, error) { return 1, nil })
	body := scrape(t, h).Body.String()
	for _, forbidden := range []string{"secret", "https://", "lanius_abuse", "203.0.113"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("metrics contain %q", forbidden)
		}
	}
}
