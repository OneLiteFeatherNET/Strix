package api_test

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

func TestBotDetailReturnsNewest20SessionsFirst(t *testing.T) {
	h := newHarness(t)
	var sessions []fixtureSession
	for n := 1; n <= 25; n++ {
		sessions = append(sessions, simpleSession(n, "203.0.113.7", minutesBefore(26-n)))
	}
	seed(t, h.mem, sessions...)

	body := decodeBotDetail(t, okBody(t, get(t, h.h, "/v1/bots/203.0.113.7")))

	var want []string
	for n := 25; n >= 6; n-- {
		want = append(want, sessionID(n))
	}
	if got := sessionIDsOf(body.RecentSessions); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("recentSessions = %d entries %v, want the 20 newest %v", len(got), got, want)
	}
}

func TestBotDetailLimitsEventsToFirst200InTimeOrder(t *testing.T) {
	h := newHarness(t)
	base := testNow.Add(-10 * time.Minute)
	var events []fixtureEvent
	for i := 0; i < 210; i++ {
		events = append(events, fixtureEvent{
			at:   base.Add(time.Duration(i) * time.Second),
			kind: "chat",
			text: ptr(fmt.Sprintf("m%03d", i)),
		})
	}
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: base, stage: store.StageChatOrCommand, events: events,
	})

	body := decodeBotDetail(t, okBody(t, get(t, h.h, "/v1/bots/203.0.113.7")))

	if len(body.RecentSessions) != 1 {
		t.Fatalf("recentSessions = %d, want 1", len(body.RecentSessions))
	}
	got := body.RecentSessions[0].Events
	if len(got) != 200 {
		t.Fatalf("events = %d, want the first 200", len(got))
	}
	if got[0].Text == nil || *got[0].Text != "m000" || got[199].Text == nil || *got[199].Text != "m199" {
		t.Errorf("events are not the first 200 in time order: first %v, last %v", got[0].Text, got[199].Text)
	}
	for i := 1; i < len(got); i++ {
		if got[i].T < got[i-1].T {
			t.Fatalf("event %d at %s comes before event %d at %s", i, got[i].T, i-1, got[i-1].T)
		}
	}
}

func TestBotDetailServesNonCanonicalAddressInCanonicalForm(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "2001:db8::1", minutesBefore(2)))

	body := decodeBotDetail(t, okBody(t, get(t, h.h, "/v1/bots/2001:DB8::0001")))

	if body.IP != "2001:db8::1" {
		t.Errorf("ip = %q, want the canonical form 2001:db8::1", body.IP)
	}
}

func TestBotDetailRejectsMalformedAddress(t *testing.T) {
	cases := map[string]string{
		"zone suffix":                 "/v1/bots/fe80::1%25eth0",
		"text that is not an address": "/v1/bots/not-an-ip",
		"address with a port":         "/v1/bots/203.0.113.7:8080",
		"incomplete address":          "/v1/bots/203.0.113",
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)

			requireJSONError(t, get(t, h.h, target), 400)
		})
	}
}

func TestBotDetailUnknownAddressIs404WithNoStore(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/bots/198.51.100.9")

	requireJSONError(t, rec, 404)
	if !strings.Contains(rec.Body.String(), "bot not found") {
		t.Errorf("404 body = %s, want the generic text", rec.Body.String())
	}
}

func TestBotDetailSuppressedAddressIs404(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(2)))
	if _, err := h.mem.Suppress(context.Background(), netip.MustParseAddr("203.0.113.7"), "removal request"); err != nil {
		t.Fatalf("Suppress: %v", err)
	}

	requireJSONError(t, get(t, h.h, "/v1/bots/203.0.113.7"), 404)
}

func TestBotDetailUnknownAddressIsNotCached(t *testing.T) {
	h := newHarness(t)
	requireStatus(t, get(t, h.h, "/v1/bots/203.0.113.7"), 404)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(2)))

	rec := get(t, h.h, "/v1/bots/203.0.113.7")

	requireStatus(t, rec, 200)
	if n := h.spy.detailCalls.Load(); n != 2 {
		t.Errorf("BotDetail calls = %d, want 2: a 404 is never stored", n)
	}
}

func TestBotDetailStoreFailureIs503WithoutLeakingError(t *testing.T) {
	h := newHarness(t)
	h.spy.fail = errStoreDown

	rec := get(t, h.h, "/v1/bots/203.0.113.7")

	requireJSONError(t, rec, 503)
	if strings.Contains(rec.Body.String(), "hunter2") {
		t.Errorf("503 body leaks the store error: %s", rec.Body.String())
	}
}

func TestBotDetailIsCachedForSixtySeconds(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(2)))

	get(t, h.h, "/v1/bots/203.0.113.7")
	h.clk.Advance(30 * time.Second)
	get(t, h.h, "/v1/bots/203.0.113.7")
	if n := h.spy.detailCalls.Load(); n != 1 {
		t.Fatalf("BotDetail calls = %d within 30 seconds, want 1", n)
	}

	h.clk.Advance(30 * time.Second)
	get(t, h.h, "/v1/bots/203.0.113.7")
	if n := h.spy.detailCalls.Load(); n != 2 {
		t.Errorf("BotDetail calls = %d after 60 seconds, want 2", n)
	}
}
