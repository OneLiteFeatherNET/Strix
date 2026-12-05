package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/stats"
)

func TestStatsWithoutRangeUsesSevenDays(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats")

	requireStatus(t, rec, 200)
	if doc := decodeDocument(t, rec.Body.Bytes()); doc.Range != "7d" {
		t.Errorf("range = %q, want 7d", doc.Range)
	}
}

func TestStatsRange24hServesHourlySeries(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats?range=24h")

	requireStatus(t, rec, 200)
	doc := decodeDocument(t, rec.Body.Bytes())
	if doc.Range != "24h" || doc.Series.Step != "1h" {
		t.Errorf("range/step = %q/%q, want 24h/1h", doc.Range, doc.Series.Step)
	}
}

func TestStatsRange30dServesDailySeries(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats?range=30d")

	requireStatus(t, rec, 200)
	doc := decodeDocument(t, rec.Body.Bytes())
	if doc.Range != "30d" || doc.Series.Step != "1d" {
		t.Errorf("range/step = %q/%q, want 30d/1d", doc.Range, doc.Series.Step)
	}
}

func TestStatsRejectsUnsupportedRange(t *testing.T) {
	cases := map[string]string{
		"one year":    "/v1/stats?range=1y",
		"empty value": "/v1/stats?range=",
		"uppercase":   "/v1/stats?range=7D",
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)

			rec := get(t, h.h, target)

			requireJSONError(t, rec, 400)
			if n := h.stats.calls.Load(); n != 0 {
				t.Errorf("statistics builder calls = %d, want 0 for an invalid range", n)
			}
		})
	}
}

func TestStatsRejectsRepeatedRange(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats?range=7d&range=24h")

	requireJSONError(t, rec, 400)
}

func TestStatsRejectsMalformedQueryEscape(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats?range=%zz")

	requireJSONError(t, rec, 400)
}

func TestStatsServesKeptDocumentWithinFiveMinutes(t *testing.T) {
	h := newHarness(t)
	first := get(t, h.h, "/v1/stats?range=7d")
	h.clk.Advance(2 * time.Minute)

	second := get(t, h.h, "/v1/stats?range=7d")

	requireStatus(t, second, 200)
	if n := h.stats.calls.Load(); n != 1 {
		t.Errorf("statistics builder calls = %d, want 1 within five minutes", n)
	}
	if first.Body.String() != second.Body.String() {
		t.Errorf("second body differs from the kept one:\n%s\n%s", first.Body.String(), second.Body.String())
	}
}

func TestStatsRecomputesAfterFiveMinutes(t *testing.T) {
	h := newHarness(t)
	first := decodeDocument(t, get(t, h.h, "/v1/stats?range=7d").Body.Bytes())
	h.clk.Advance(5*time.Minute + time.Second)

	rec := get(t, h.h, "/v1/stats?range=7d")

	requireStatus(t, rec, 200)
	if n := h.stats.calls.Load(); n != 2 {
		t.Errorf("statistics builder calls = %d, want 2 after five minutes", n)
	}
	if doc := decodeDocument(t, rec.Body.Bytes()); doc.GeneratedAt == first.GeneratedAt {
		t.Errorf("generatedAt = %q after the refresh, want the new fetch time", doc.GeneratedAt)
	}
}

func TestStatsRangesHaveSeparateEntries(t *testing.T) {
	h := newHarness(t)
	get(t, h.h, "/v1/stats?range=7d")
	get(t, h.h, "/v1/stats?range=24h")

	get(t, h.h, "/v1/stats?range=7d")
	get(t, h.h, "/v1/stats?range=24h")

	if n := h.stats.calls.Load(); n != 2 {
		t.Errorf("statistics builder calls = %d, want 2 (one per range)", n)
	}
}

func TestStatsFailureWithoutLastGoodValueIs503(t *testing.T) {
	h := newHarness(t)
	h.stats.fn = func(context.Context, stats.RangeSpec) (stats.Document, error) {
		return stats.Document{}, errStoreDown
	}

	rec := get(t, h.h, "/v1/stats?range=7d")

	requireJSONError(t, rec, 503)
	body := rec.Body.String()
	if strings.Contains(body, "totals") {
		t.Errorf("503 body carries statistics fields: %s", body)
	}
	if strings.Contains(body, "hunter2") || strings.Contains(body, "connection refused") {
		t.Errorf("503 body leaks the backend error: %s", body)
	}
}

func TestStatsFailureAfterGoodValueServesOldValue(t *testing.T) {
	h := newHarness(t)
	good := decodeDocument(t, get(t, h.h, "/v1/stats?range=30d").Body.Bytes())
	h.clk.Advance(6 * time.Minute)
	h.stats.fn = func(context.Context, stats.RangeSpec) (stats.Document, error) {
		return stats.Document{}, errStoreDown
	}

	rec := get(t, h.h, "/v1/stats?range=30d")

	requireStatus(t, rec, 200)
	doc := decodeDocument(t, rec.Body.Bytes())
	if doc.GeneratedAt != good.GeneratedAt {
		t.Errorf("generatedAt = %q, want the original %q", doc.GeneratedAt, good.GeneratedAt)
	}
	if doc.Totals.Handshakes != good.Totals.Handshakes {
		t.Errorf("handshakes = %d, want the last good value %d", doc.Totals.Handshakes, good.Totals.Handshakes)
	}
}

func TestStatsNilTopListsAreServedAsEmptyArrays(t *testing.T) {
	h := newHarness(t)
	h.stats.fn = func(_ context.Context, r stats.RangeSpec) (stats.Document, error) {
		return stats.Document{GeneratedAt: testNow.Format(time.RFC3339), Range: r.Name}, nil
	}

	rec := get(t, h.h, "/v1/stats?range=7d")

	requireStatus(t, rec, 200)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("body is not an object: %v", err)
	}
	for _, key := range []string{"topCountries", "topClientBrands", "topCommands", "protocolVersions", "payloadKinds"} {
		if got := string(raw[key]); got != "[]" {
			t.Errorf("%s = %s, want []", key, got)
		}
	}
}
