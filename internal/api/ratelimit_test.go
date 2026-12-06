package api_test

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// rateLimitPolicy is the schedule of the API cases. The API only reads the offenses, so the durations
// matter only for the ban end that the offenses carry.
var rateLimitPolicy = store.BanPolicy{Durations: []time.Duration{time.Hour, 6 * time.Hour}, Lookback: 720 * time.Hour}

// newRateLimitHarness is newHarness with the rate-limit fields enabled or disabled.
func newRateLimitHarness(t *testing.T, enabled bool) *harness {
	t.Helper()
	clk := clock.NewFake(testNow)
	mem := storetest.NewMemory()
	spy := &spyStore{Store: mem}
	st := echoStats(clk)
	srv := api.New(api.Options{
		Store:          spy,
		Stats:          st,
		Clock:          clk,
		AllowedOrigins: []string{testOrigin},
		RateLimit:      api.RateLimitView{Enabled: enabled, Lookback: 720 * time.Hour},
	})
	return &harness{clk: clk, mem: mem, spy: spy, stats: st, srv: srv, h: srv.Handler()}
}

// openBan records an open offense of ip detected at detected, with the first ban length of the policy.
func openBan(t *testing.T, mem *storetest.Memory, ip string, detected time.Time) {
	t.Helper()
	if _, err := mem.ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: rateLimitPolicy,
		Opens:  []store.NewOffense{{IP: netip.MustParseAddr(ip), DetectedAt: detected}},
	}); err != nil {
		t.Fatalf("open offense: %v", err)
	}
}

// listedItem returns the item of ip in the bot list of the harness, failing when it is absent.
func listedItem(t *testing.T, h *harness, ip string) botJSON {
	t.Helper()
	for _, item := range decodeBotList(t, okBody(t, get(t, h.h, "/v1/bots"))).Items {
		if item.IP == ip {
			return item
		}
	}
	t.Fatalf("bot %s is not in the list", ip)
	return botJSON{}
}

func TestBotItemReportsActiveBanWithItsDetectionAndEnd(t *testing.T) {
	h := newRateLimitHarness(t, true)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(30)))
	detected := testNow.Add(-10 * time.Minute)
	openBan(t, h.mem, "203.0.113.7", detected)

	item := listedItem(t, h, "203.0.113.7")

	if !item.RateLimited {
		t.Error("rateLimited = false, want true for an active ban")
	}
	if item.RateLimitedSince == nil || *item.RateLimitedSince != detected.UTC().Format(time.RFC3339) {
		t.Errorf("rateLimitedSince = %v, want %s", item.RateLimitedSince, detected.UTC().Format(time.RFC3339))
	}
	if item.RateLimitedUntil == nil || *item.RateLimitedUntil != detected.Add(time.Hour).UTC().Format(time.RFC3339) {
		t.Errorf("rateLimitedUntil = %v, want detection plus 1h", item.RateLimitedUntil)
	}
	if item.RateLimitOffenses != 1 {
		t.Errorf("rateLimitOffenses = %d, want 1", item.RateLimitOffenses)
	}
}

func TestBotNeverRateLimitedReportsFalseAndNulls(t *testing.T) {
	h := newRateLimitHarness(t, true)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(30)))

	item := listedItem(t, h, "203.0.113.7")

	if item.RateLimited || item.RateLimitedSince != nil || item.RateLimitedUntil != nil || item.RateLimitOffenses != 0 {
		t.Errorf("rate-limit fields = %+v, want false, null, null and 0", item)
	}
}

func TestExpiredBanIsNotReportedAsRateLimited(t *testing.T) {
	h := newRateLimitHarness(t, true)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(30)))
	openBan(t, h.mem, "203.0.113.7", testNow.Add(-3*time.Hour))

	item := listedItem(t, h, "203.0.113.7")

	if item.RateLimited {
		t.Error("rateLimited = true for a ban that ended an hour ago")
	}
	if item.RateLimitOffenses != 1 {
		t.Errorf("rateLimitOffenses = %d, want 1 (the offense is inside the lookback)", item.RateLimitOffenses)
	}
}

func TestBotBytesAreNullWithoutMeasuredSessionAndIntegersOtherwise(t *testing.T) {
	h := newRateLimitHarness(t, true)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(30)))
	seed(t, h.mem, simpleSession(2, "203.0.113.8", minutesBefore(30)))
	withBytes := simpleSession(3, "203.0.113.8", minutesBefore(20))
	withBytes.bytesIn, withBytes.bytesOut = ptr(int64(1200)), ptr(int64(5400))
	seed(t, h.mem, withBytes)

	if item := listedItem(t, h, "203.0.113.7"); item.BytesIn != nil || item.BytesOut != nil {
		t.Errorf("bot without measured sessions has bytes %v / %v, want null", item.BytesIn, item.BytesOut)
	}
	item := listedItem(t, h, "203.0.113.8")
	if item.BytesIn == nil || *item.BytesIn != 1200 || item.BytesOut == nil || *item.BytesOut != 5400 {
		t.Errorf("bot bytes = %v / %v, want 1200 / 5400", item.BytesIn, item.BytesOut)
	}
}

func TestBotDetailSessionsCarryBytes(t *testing.T) {
	h := newRateLimitHarness(t, true)
	fs := simpleSession(1, "203.0.113.7", minutesBefore(30))
	fs.bytesIn, fs.bytesOut = ptr(int64(1200)), ptr(int64(5400))
	seed(t, h.mem, fs)

	body := decodeBotDetail(t, okBody(t, get(t, h.h, "/v1/bots/203.0.113.7")))

	if len(body.RecentSessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(body.RecentSessions))
	}
	s := body.RecentSessions[0]
	if s.BytesIn == nil || *s.BytesIn != 1200 || s.BytesOut == nil || *s.BytesOut != 5400 {
		t.Errorf("session bytes = %v / %v, want 1200 / 5400", s.BytesIn, s.BytesOut)
	}
}

func TestRateLimitedFilterKeepsOnlyActiveBans(t *testing.T) {
	h := newRateLimitHarness(t, true)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(30)), simpleSession(2, "203.0.113.8", minutesBefore(20)))
	openBan(t, h.mem, "203.0.113.7", testNow.Add(-5*time.Minute))

	items := decodeBotList(t, okBody(t, get(t, h.h, "/v1/bots?rate_limited=true"))).Items

	if len(items) != 1 || items[0].IP != "203.0.113.7" {
		t.Errorf("rate_limited=true items = %v, want only 203.0.113.7", items)
	}
	if f := h.spy.lastBotFilter(); !f.RateLimited {
		t.Error("the store filter does not carry RateLimited")
	}
}

func TestRateLimitedFilterRejectsInvalidValuesWithoutStoreCall(t *testing.T) {
	for _, q := range []string{"rate_limited=yes", "rate_limited=false", "rate_limited=true&rate_limited=true"} {
		h := newRateLimitHarness(t, true)
		rec := get(t, h.h, "/v1/bots?"+q)
		requireStatus(t, rec, http.StatusBadRequest)
		requireJSONError(t, rec, http.StatusBadRequest)
		if n := h.spy.listCalls.Load(); n != 0 {
			t.Errorf("%s: store was queried %d times, want none", q, n)
		}
	}
}

func TestRateLimitedFilterCombinesWithOtherFiltersAsAnd(t *testing.T) {
	h := newRateLimitHarness(t, true)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(30)))
	openBan(t, h.mem, "203.0.113.7", testNow.Add(-5*time.Minute))

	get(t, h.h, "/v1/bots?rate_limited=true&stage=ping&asn=64500")
	f := h.spy.lastBotFilter()

	if !f.RateLimited || f.Stage != store.StagePing || f.ASN != 64500 {
		t.Errorf("store filter = rateLimited %v stage %v asn %d, want all three set", f.RateLimited, f.Stage, f.ASN)
	}
}

func TestDisabledRateLimitReportsFalseNullAndZeroEvenWithStoredBans(t *testing.T) {
	h := newRateLimitHarness(t, false)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(30)))
	openBan(t, h.mem, "203.0.113.7", testNow.Add(-5*time.Minute))

	item := listedItem(t, h, "203.0.113.7")

	if item.RateLimited || item.RateLimitedSince != nil || item.RateLimitedUntil != nil || item.RateLimitOffenses != 0 {
		t.Errorf("disabled rate-limit fields = %+v, want false, null, null and 0", item)
	}
}

func TestDisabledRateLimitAnswersTheFilterWithAnEmptyListAndNoStoreCall(t *testing.T) {
	h := newRateLimitHarness(t, false)
	rec := get(t, h.h, "/v1/bots?rate_limited=true")
	requireStatus(t, rec, http.StatusOK)

	if items := decodeBotList(t, rec.Body.Bytes()).Items; len(items) != 0 {
		t.Errorf("items = %d, want none", len(items))
	}
	if n := h.spy.listCalls.Load(); n != 0 {
		t.Errorf("store was queried %d times, want none", n)
	}
}

func TestSuppressedBotIsNotListedAsRateLimited(t *testing.T) {
	h := newRateLimitHarness(t, true)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(30)))
	openBan(t, h.mem, "203.0.113.7", testNow.Add(-5*time.Minute))
	if _, err := h.mem.Suppress(context.Background(), netip.MustParseAddr("203.0.113.7"), "test"); err != nil {
		t.Fatal(err)
	}

	items := decodeBotList(t, okBody(t, get(t, h.h, "/v1/bots?rate_limited=true"))).Items
	if len(items) != 0 {
		t.Errorf("suppressed address listed as rate-limited: %v", items)
	}
	requireStatus(t, get(t, h.h, "/v1/bots/203.0.113.7"), http.StatusNotFound)
}

func TestMetricsIsNotRoutedOnThePublicAPI(t *testing.T) {
	h := newRateLimitHarness(t, true)
	rec := get(t, h.h, "/metrics")
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /metrics = %d, want 404 on the public router", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "strix_") {
		t.Error("the public router served a metric")
	}
}
