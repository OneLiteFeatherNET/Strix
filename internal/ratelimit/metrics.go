package ratelimit

import (
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// Metrics counts the firewall calls of the reconciler. The zero value is ready to use; a nil *Metrics
// ignores every update and reads as zero, so the reconciler runs without one.
type Metrics struct {
	polls    [2]atomic.Int64 // index 0 ok, 1 error
	removals [2]atomic.Int64
	readds   [2]atomic.Int64
	notEnf   atomic.Int64
	lastSucc atomic.Int64 // Unix seconds of the last successful poll; zero before the first
}

// resultIndex maps a result to its counter index.
func resultIndex(ok bool) int {
	if ok {
		return 0
	}
	return 1
}

func (m *Metrics) poll(ok bool) {
	if m != nil {
		m.polls[resultIndex(ok)].Add(1)
	}
}

func (m *Metrics) removal(ok bool) {
	if m != nil {
		m.removals[resultIndex(ok)].Add(1)
	}
}

func (m *Metrics) readd(ok bool) {
	if m != nil {
		m.readds[resultIndex(ok)].Add(1)
	}
}

func (m *Metrics) setLastSuccess(t time.Time) {
	if m != nil {
		m.lastSucc.Store(t.Unix())
	}
}

func (m *Metrics) setNotEnforced(n int) {
	if m != nil {
		m.notEnf.Store(int64(n))
	}
}

// The count methods read the counters for the text writer and the tests.
func (m *Metrics) pollCount(ok bool) int64 {
	if m == nil {
		return 0
	}
	return m.polls[resultIndex(ok)].Load()
}

func (m *Metrics) removalCount(ok bool) int64 {
	if m == nil {
		return 0
	}
	return m.removals[resultIndex(ok)].Load()
}

func (m *Metrics) readdCount(ok bool) int64 {
	if m == nil {
		return 0
	}
	return m.readds[resultIndex(ok)].Load()
}

func (m *Metrics) notEnforcedCount() int64 {
	if m == nil {
		return 0
	}
	return m.notEnf.Load()
}

// WriteText writes the series of the Prometheus text format. rateLimitedSources is the number of
// public addresses with an active ban, read from the store by the caller. The output carries no
// address, no secret and no URL.
func (m *Metrics) WriteText(w io.Writer, rateLimitedSources int64) error {
	var lastSuccess int64
	if m != nil {
		lastSuccess = m.lastSucc.Load()
	}
	lines := []string{
		"# TYPE strix_opnsense_polls_total counter",
		fmt.Sprintf(`strix_opnsense_polls_total{result="ok"} %d`, m.pollCount(true)),
		fmt.Sprintf(`strix_opnsense_polls_total{result="error"} %d`, m.pollCount(false)),
		"# TYPE strix_opnsense_removals_total counter",
		fmt.Sprintf(`strix_opnsense_removals_total{result="ok"} %d`, m.removalCount(true)),
		fmt.Sprintf(`strix_opnsense_removals_total{result="error"} %d`, m.removalCount(false)),
		"# TYPE strix_opnsense_readds_total counter",
		fmt.Sprintf(`strix_opnsense_readds_total{result="ok"} %d`, m.readdCount(true)),
		fmt.Sprintf(`strix_opnsense_readds_total{result="error"} %d`, m.readdCount(false)),
		"# TYPE strix_opnsense_last_success_timestamp_seconds gauge",
		fmt.Sprintf("strix_opnsense_last_success_timestamp_seconds %d", lastSuccess),
		"# TYPE strix_rate_limited_sources gauge",
		fmt.Sprintf("strix_rate_limited_sources %d", rateLimitedSources),
		"# TYPE strix_rate_limit_bans_not_enforced gauge",
		fmt.Sprintf("strix_rate_limit_bans_not_enforced %d", m.notEnforcedCount()),
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}
