package api_test

import (
	"fmt"
	"testing"
)

func TestBotListCacheHoldsAtMost256KeysAndEvictsLeastRecentlyUsed(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(2)))
	for i := 0; i < 256; i++ {
		get(t, h.h, fmt.Sprintf("/v1/bots?q=k%03d", i))
	}
	if n := h.spy.listCalls.Load(); n != 256 {
		t.Fatalf("ListBots calls = %d after 256 distinct keys, want 256", n)
	}

	// The 257th key evicts k000, the least recently used one.
	get(t, h.h, "/v1/bots?q=k256")
	get(t, h.h, "/v1/bots?q=k255")
	if n := h.spy.listCalls.Load(); n != 257 {
		t.Fatalf("ListBots calls = %d after key 257, want 257: k255 must still be cached", n)
	}

	get(t, h.h, "/v1/bots?q=k000")

	if n := h.spy.listCalls.Load(); n != 258 {
		t.Errorf("ListBots calls = %d, want 258: the evicted k000 is computed again", n)
	}
}
