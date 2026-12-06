package ratelimit

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

// text renders the metrics with a fixed rateLimitedSources value.
func text(t *testing.T, m *Metrics, sources int64) string {
	t.Helper()
	var buf bytes.Buffer
	if err := m.WriteText(&buf, sources); err != nil {
		t.Fatalf("WriteText: %v", err)
	}
	return buf.String()
}

func TestFailedPollIsCountedAsErrorSeries(t *testing.T) {
	m := &Metrics{}
	m.poll(false)

	if out := text(t, m, 0); !strings.Contains(out, `strix_opnsense_polls_total{result="error"} 1`) {
		t.Errorf("output has no poll error count of 1:\n%s", out)
	}
}

func TestFailedRemovalAndReAddAreCountedAsErrorSeries(t *testing.T) {
	m := &Metrics{}
	m.removal(false)
	m.readd(false)
	out := text(t, m, 0)

	for _, want := range []string{
		`strix_opnsense_removals_total{result="error"} 1`,
		`strix_opnsense_readds_total{result="error"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestLastSuccessIsUnixSecondsOfTheLastSuccessfulPoll(t *testing.T) {
	m := &Metrics{}
	at := time.Date(2026, 12, 6, 12, 30, 0, 0, time.UTC)
	m.setLastSuccess(at)

	want := fmt.Sprintf("strix_opnsense_last_success_timestamp_seconds %d", at.Unix())
	if out := text(t, m, 0); !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

func TestNotEnforcedGaugeIsTheLastCycleValue(t *testing.T) {
	m := &Metrics{}
	m.setNotEnforced(2)
	m.setNotEnforced(0)

	if out := text(t, m, 0); !strings.Contains(out, "strix_rate_limit_bans_not_enforced 0") {
		t.Errorf("gauge is not the last value:\n%s", out)
	}
}

func TestRateLimitedSourcesIsTheValueOfTheCaller(t *testing.T) {
	if out := text(t, &Metrics{}, 7); !strings.Contains(out, "strix_rate_limited_sources 7") {
		t.Errorf("output lacks the caller's count:\n%s", out)
	}
}

func TestOutputCarriesNoAddressNoSecretAndNoURL(t *testing.T) {
	m := &Metrics{}
	m.poll(true)
	m.removal(false)
	out := text(t, m, 3)

	for _, forbidden := range []string{"203.0.113", "secret", "https://", "lanius_abuse"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("output contains %q:\n%s", forbidden, out)
		}
	}
}

func TestNilMetricsWritesZeroSeries(t *testing.T) {
	var m *Metrics
	m.poll(false) // must not panic
	out := text(t, m, 0)

	if !strings.Contains(out, `strix_opnsense_polls_total{result="ok"} 0`) {
		t.Errorf("nil metrics do not write zero series:\n%s", out)
	}
}

func TestSeriesNamesMatchTheSpecification(t *testing.T) {
	out := text(t, &Metrics{}, 0)
	for _, name := range []string{
		"strix_opnsense_polls_total",
		"strix_opnsense_removals_total",
		"strix_opnsense_readds_total",
		"strix_opnsense_last_success_timestamp_seconds",
		"strix_rate_limited_sources",
		"strix_rate_limit_bans_not_enforced",
	} {
		if !strings.Contains(out, name) {
			t.Errorf("output lacks series %s", name)
		}
	}
}
