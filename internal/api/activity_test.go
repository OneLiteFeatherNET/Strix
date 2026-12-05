package api_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

func TestActivityListsNewestSessionsFirst(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		simpleSession(1, "203.0.113.1", minutesBefore(30)),
		simpleSession(2, "203.0.113.2", minutesBefore(5)),
		simpleSession(3, "203.0.113.1", minutesBefore(10)),
	)

	body := decodeActivity(t, okBody(t, get(t, h.h, "/v1/activity")))

	want := []string{sessionID(2), sessionID(3), sessionID(1)}
	if got := activitySessionIDs(body.Items); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("activity sessions = %v, want %v", got, want)
	}
}

func TestActivityDefaultsToFiftyItems(t *testing.T) {
	h := newHarness(t)
	for n := 1; n <= 60; n++ {
		seed(t, h.mem, simpleSession(n, fmt.Sprintf("10.0.0.%d", n), minutesBefore(n)))
	}

	body := decodeActivity(t, okBody(t, get(t, h.h, "/v1/activity")))

	if len(body.Items) != 50 {
		t.Errorf("items = %d, want 50 by default", len(body.Items))
	}
}

func TestActivityRejectsInvalidLimit(t *testing.T) {
	cases := map[string]string{
		"above maximum": "101",
		"zero":          "0",
		"letters":       "many",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)

			requireJSONError(t, get(t, h.h, "/v1/activity?limit="+value), 400)
		})
	}
}

func TestActivityItemCarriesSessionAndBotFields(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n:        1,
		ip:       "203.0.113.7",
		started:  minutesBefore(4),
		stage:    store.StageLogin,
		username: ptr("steve"),
		brand:    ptr("vanilla"),
		server:   ptr("play.example.net"),
		protocol: ptr("774"),
		intent:   ptr("login"),
		geo:      &store.Geo{ASN: ptr(int32(64500)), ASOrg: ptr("Example Hosting"), Country: ptr("DE")},
		events:   []fixtureEvent{{at: minutesBefore(4), kind: "handshake"}},
	})

	body := decodeActivity(t, okBody(t, get(t, h.h, "/v1/activity")))

	if len(body.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(body.Items))
	}
	it := body.Items[0]
	if it.IP != "203.0.113.7" || it.Country == nil || *it.Country != "DE" || it.ASN == nil || *it.ASN != 64500 || it.ASOrg == nil || *it.ASOrg != "Example Hosting" {
		t.Errorf("bot fields = ip %q country %v asn %v asOrg %v", it.IP, it.Country, it.ASN, it.ASOrg)
	}
	if it.Username == nil || *it.Username != "steve" || it.Stage == nil || *it.Stage != "login" || it.Brand == nil || *it.Brand != "vanilla" {
		t.Errorf("session fields = username %v stage %v brand %v", it.Username, it.Stage, it.Brand)
	}
}

func TestActivityIsCachedForSixtySeconds(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(2)))

	get(t, h.h, "/v1/activity")
	h.clk.Advance(30 * time.Second)
	get(t, h.h, "/v1/activity")
	if n := h.spy.activityCalls.Load(); n != 1 {
		t.Fatalf("Activity calls = %d within 30 seconds, want 1", n)
	}

	h.clk.Advance(30 * time.Second)
	get(t, h.h, "/v1/activity")
	if n := h.spy.activityCalls.Load(); n != 2 {
		t.Errorf("Activity calls = %d after 60 seconds, want 2", n)
	}
}

func TestActivityStoreFailureIs503(t *testing.T) {
	h := newHarness(t)
	h.spy.fail = errStoreDown

	requireJSONError(t, get(t, h.h, "/v1/activity"), 503)
}
