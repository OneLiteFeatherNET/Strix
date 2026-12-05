package api_test

import (
	"context"
	"fmt"
	"net/netip"
	"testing"
	"time"
)

// suppress removes the address from the store the way the operator command does.
func suppress(t *testing.T, h *harness, ip string) {
	t.Helper()
	if _, err := h.mem.Suppress(context.Background(), netip.MustParseAddr(ip), "removal request"); err != nil {
		t.Fatalf("Suppress(%s): %v", ip, err)
	}
}

func TestSuppressedBotLeavesListOnceCacheExpires(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		simpleSession(1, "203.0.113.7", minutesBefore(2)),
		simpleSession(2, "198.51.100.9", minutesBefore(3)),
	)
	before := ipsOf(listBots(t, h.h, "").Items)
	suppress(t, h, "203.0.113.7")
	h.clk.Advance(60 * time.Second)

	after := ipsOf(listBots(t, h.h, "").Items)

	if fmt.Sprint(before) != fmt.Sprint([]string{"203.0.113.7", "198.51.100.9"}) {
		t.Fatalf("before suppression items = %v", before)
	}
	if fmt.Sprint(after) != fmt.Sprint([]string{"198.51.100.9"}) {
		t.Errorf("after suppression items = %v, want the suppressed bot gone", after)
	}
}

func TestSuppressedAddressIsAbsentFromActivity(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		simpleSession(1, "203.0.113.7", minutesBefore(2)),
		simpleSession(2, "198.51.100.9", minutesBefore(3)),
	)
	suppress(t, h, "203.0.113.7")

	body := decodeActivity(t, okBody(t, get(t, h.h, "/v1/activity")))

	if fmt.Sprint(activitySessionIDs(body.Items)) != fmt.Sprint([]string{sessionID(2)}) {
		t.Errorf("activity sessions = %v, want only the session of 198.51.100.9", activitySessionIDs(body.Items))
	}
}

func TestSuppressedAddressGets404OnDetailAfterBeingCached(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(2)))
	requireStatus(t, get(t, h.h, "/v1/bots/203.0.113.7"), 200)
	suppress(t, h, "203.0.113.7")
	h.clk.Advance(60 * time.Second)

	requireJSONError(t, get(t, h.h, "/v1/bots/203.0.113.7"), 404)
}
