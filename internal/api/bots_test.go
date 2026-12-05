package api_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// okBody fails the test unless rec answered 200 and returns the body.
func okBody(t *testing.T, rec *httptest.ResponseRecorder) []byte {
	t.Helper()
	requireStatus(t, rec, 200)
	return rec.Body.Bytes()
}

// listBots requests the bot list with the given query string and returns the decoded page.
func listBots(t *testing.T, h http.Handler, query string) botListBody {
	t.Helper()
	return decodeBotList(t, okBody(t, get(t, h, "/v1/bots?"+query)))
}

// walkBots follows nextCursor from the first page of query until it is null, and returns every
// page. It fails the test if the walk does not end.
func walkBots(t *testing.T, h http.Handler, query string) [][]botJSON {
	t.Helper()
	var pages [][]botJSON
	cursor := ""
	for i := 0; i < 1000; i++ {
		target := "/v1/bots?" + query
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		page := decodeBotList(t, okBody(t, get(t, h, target)))
		pages = append(pages, page.Items)
		if page.NextCursor == nil {
			return pages
		}
		cursor = *page.NextCursor
	}
	t.Fatal("bot list walk did not end after 1000 pages")
	return nil
}

// flatten joins pages into one list of addresses.
func flatten(pages [][]botJSON) []string {
	var out []string
	for _, p := range pages {
		out = append(out, ipsOf(p)...)
	}
	return out
}

// seedManyBots stores count bots with one session each. Bots 2k and 2k+1 share their last-seen
// time, so the keyset pagination has ties to break by address.
func seedManyBots(t *testing.T, st store.Store, count int) {
	t.Helper()
	for i := 0; i < count; i++ {
		ip := fmt.Sprintf("10.0.0.%d", i+1)
		seed(t, st, simpleSession(i+1, ip, minutesBefore(i/2)))
	}
}

func TestBotListDefaultsToLastSeenNewestFirst(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		simpleSession(1, "203.0.113.1", minutesBefore(30)),
		simpleSession(2, "203.0.113.2", minutesBefore(10)),
		simpleSession(3, "203.0.113.3", minutesBefore(20)),
	)

	body := decodeBotList(t, okBody(t, get(t, h.h, "/v1/bots")))

	want := []string{"203.0.113.2", "203.0.113.3", "203.0.113.1"}
	if got := ipsOf(body.Items); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("items = %v, want %v", got, want)
	}
}

func TestBotListDefaultLimitIsFifty(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 60)

	body := decodeBotList(t, okBody(t, get(t, h.h, "/v1/bots")))

	if len(body.Items) != 50 {
		t.Errorf("items = %d, want 50 by default", len(body.Items))
	}
	if body.NextCursor == nil {
		t.Errorf("nextCursor = nil, want a cursor because more bots exist")
	}
}

func TestBotListSortBySessionsPutsMostSessionsFirst(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		simpleSession(1, "203.0.113.1", minutesBefore(5)),
		simpleSession(2, "203.0.113.2", minutesBefore(60)),
		simpleSession(3, "203.0.113.2", minutesBefore(61)),
		simpleSession(4, "203.0.113.2", minutesBefore(62)),
	)

	got := ipsOf(listBots(t, h.h, "sort=sessions").Items)

	if fmt.Sprint(got) != fmt.Sprint([]string{"203.0.113.2", "203.0.113.1"}) {
		t.Errorf("sort=sessions items = %v, want the bot with three sessions first", got)
	}
}

func TestBotListSortByFirstSeenUsesEarliestSession(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		simpleSession(1, "203.0.113.1", minutesBefore(100)),
		simpleSession(2, "203.0.113.1", minutesBefore(5)),
		simpleSession(3, "203.0.113.2", minutesBefore(50)),
	)

	byLast := ipsOf(listBots(t, h.h, "sort=last_seen").Items)
	byFirst := ipsOf(listBots(t, h.h, "sort=first_seen").Items)

	if fmt.Sprint(byLast) != fmt.Sprint([]string{"203.0.113.1", "203.0.113.2"}) {
		t.Errorf("sort=last_seen items = %v", byLast)
	}
	if fmt.Sprint(byFirst) != fmt.Sprint([]string{"203.0.113.2", "203.0.113.1"}) {
		t.Errorf("sort=first_seen items = %v, want the bot seen first 50 minutes ago first", byFirst)
	}
}

func TestBotListRejectsUnknownSort(t *testing.T) {
	h := newHarness(t)

	requireJSONError(t, get(t, h.h, "/v1/bots?sort=name"), 400)
}

func TestBotListRejectsUnknownStage(t *testing.T) {
	h := newHarness(t)

	requireJSONError(t, get(t, h.h, "/v1/bots?stage=mail"), 400)
}

func TestBotListFiltersByStage(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		fixtureSession{n: 1, ip: "203.0.113.1", started: minutesBefore(3), stage: store.StagePing, events: []fixtureEvent{{at: minutesBefore(3), kind: "handshake"}}},
		fixtureSession{n: 2, ip: "203.0.113.2", started: minutesBefore(2), stage: store.StageLogin, events: []fixtureEvent{{at: minutesBefore(2), kind: "login"}}},
		fixtureSession{n: 3, ip: "203.0.113.3", started: minutesBefore(1), stage: store.StagePayload, events: []fixtureEvent{{at: minutesBefore(1), kind: "payload"}}},
	)

	body := listBots(t, h.h, "stage=payload")

	if got := ipsOf(body.Items); fmt.Sprint(got) != fmt.Sprint([]string{"203.0.113.3"}) {
		t.Errorf("stage=payload items = %v, want only 203.0.113.3", got)
	}
	for _, it := range body.Items {
		if it.MaxStage == nil || *it.MaxStage != "payload" {
			t.Errorf("item %s maxStage = %v, want payload", it.IP, it.MaxStage)
		}
	}
}

func TestBotListFiltersByCountryIgnoringCase(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		fixtureSession{n: 1, ip: "203.0.113.1", started: minutesBefore(2), stage: store.StagePing, geo: &store.Geo{Country: ptr("DE")}, events: []fixtureEvent{{at: minutesBefore(2), kind: "handshake"}}},
		fixtureSession{n: 2, ip: "203.0.113.2", started: minutesBefore(1), stage: store.StagePing, geo: &store.Geo{Country: ptr("US")}, events: []fixtureEvent{{at: minutesBefore(1), kind: "handshake"}}},
	)

	body := listBots(t, h.h, "country=de")

	if got := ipsOf(body.Items); fmt.Sprint(got) != fmt.Sprint([]string{"203.0.113.1"}) {
		t.Errorf("country=de items = %v, want only 203.0.113.1", got)
	}
	if body.Items[0].Country == nil || *body.Items[0].Country != "DE" {
		t.Errorf("country = %v, want DE in upper case", body.Items[0].Country)
	}
}

func TestBotListRejectsInvalidCountry(t *testing.T) {
	cases := map[string]string{
		"full name":        "Germany",
		"one letter":       "D",
		"letter and digit": "1A",
		"non-ASCII letter": "%C3%84T",
		"punctuation":      "D-",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)

			requireJSONError(t, get(t, h.h, "/v1/bots?country="+value), 400)
		})
	}
}

func TestBotListRejectsLimitOutsideRange(t *testing.T) {
	cases := map[string]string{
		"zero":     "0",
		"too big":  "101",
		"empty":    "",
		"letters":  "x",
		"negative": "-1",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)

			requireJSONError(t, get(t, h.h, "/v1/bots?limit="+value), 400)
		})
	}
}

func TestBotListAcceptsLimitBoundaries(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 3)

	one := listBots(t, h.h, "limit=1")
	hundred := listBots(t, h.h, "limit=100")

	if len(one.Items) != 1 || one.NextCursor == nil {
		t.Errorf("limit=1: items = %d, nextCursor nil = %v; want 1 item and a cursor", len(one.Items), one.NextCursor == nil)
	}
	if len(hundred.Items) != 3 || hundred.NextCursor != nil {
		t.Errorf("limit=100: items = %d, nextCursor nil = %v; want 3 items and no cursor", len(hundred.Items), hundred.NextCursor == nil)
	}
}

func TestBotListRejectsQueryOfSixtyFiveRunes(t *testing.T) {
	h := newHarness(t)

	requireJSONError(t, get(t, h.h, "/v1/bots?q="+url.QueryEscape(strings.Repeat("a", 65))), 400)
}

func TestBotListAcceptsQueryOfSixtyFourRunes(t *testing.T) {
	h := newHarness(t)

	okBody(t, get(t, h.h, "/v1/bots?q="+url.QueryEscape(strings.Repeat("ä", 64))))
}

func TestBotListRejectsEmptyQuery(t *testing.T) {
	h := newHarness(t)

	requireJSONError(t, get(t, h.h, "/v1/bots?q="), 400)
}

func TestBotListQueryMatchesAddressPrefix(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		simpleSession(1, "203.0.113.7", minutesBefore(2)),
		simpleSession(2, "198.51.100.9", minutesBefore(1)),
	)

	got := ipsOf(listBots(t, h.h, "q=203.0.113").Items)

	if fmt.Sprint(got) != fmt.Sprint([]string{"203.0.113.7"}) {
		t.Errorf("q=203.0.113 items = %v, want only 203.0.113.7", got)
	}
}

func TestBotListQueryMatchesOrganisationIgnoringCase(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		fixtureSession{n: 1, ip: "203.0.113.7", started: minutesBefore(2), stage: store.StagePing, geo: &store.Geo{ASOrg: ptr("Example Hosting")}, events: []fixtureEvent{{at: minutesBefore(2), kind: "handshake"}}},
		fixtureSession{n: 2, ip: "198.51.100.9", started: minutesBefore(1), stage: store.StagePing, geo: &store.Geo{ASOrg: ptr("Other Transit")}, events: []fixtureEvent{{at: minutesBefore(1), kind: "handshake"}}},
	)

	got := ipsOf(listBots(t, h.h, "q=HOSTING").Items)

	if fmt.Sprint(got) != fmt.Sprint([]string{"203.0.113.7"}) {
		t.Errorf("q=HOSTING items = %v, want only the hosting bot", got)
	}
}

func TestBotListQueryTreatsWildcardsLiterally(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 5)

	percent := listBots(t, h.h, "q=%25")
	underscore := listBots(t, h.h, "q=_")

	if len(percent.Items) != 0 {
		t.Errorf("q=%% items = %v, want none: the percent sign is literal", ipsOf(percent.Items))
	}
	if len(underscore.Items) != 0 {
		t.Errorf("q=_ items = %v, want none: the underscore is literal", ipsOf(underscore.Items))
	}
}

func TestBotListRejectsRepeatedParameter(t *testing.T) {
	cases := map[string]string{
		"sort":    "sort=last_seen&sort=sessions",
		"stage":   "stage=login&stage=payload",
		"country": "country=DE&country=US",
		"q":       "q=a&q=b",
		"limit":   "limit=5&limit=6",
		"cursor":  "cursor=a&cursor=b",
	}
	for name, query := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)

			requireJSONError(t, get(t, h.h, "/v1/bots?"+query), 400)
		})
	}
}

func TestBotListIgnoresUnknownParameters(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 3)

	plain := decodeBotList(t, okBody(t, get(t, h.h, "/v1/bots")))
	withExtra := decodeBotList(t, okBody(t, get(t, h.h, "/v1/bots?foo=1&foo=2&utm=x")))

	if fmt.Sprint(ipsOf(withExtra.Items)) != fmt.Sprint(ipsOf(plain.Items)) {
		t.Errorf("unknown parameters changed the items: %v, want %v", ipsOf(withExtra.Items), ipsOf(plain.Items))
	}
}

// cursorWithFields encodes a cursor from a raw JSON object, the way a client would send it back.
func cursorWithFields(raw string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func TestBotListRejectsMalformedCursor(t *testing.T) {
	cases := map[string]string{
		"not base64":             "not-a-cursor!",
		"not json":               base64.RawURLEncoding.EncodeToString([]byte("hello")),
		"time is a number":       cursorWithFields(`{"s":"last_seen","t":5,"ip":"10.0.0.1"}`),
		"unparseable ip":         cursorWithFields(`{"s":"last_seen","t":"2026-12-05T11:00:00Z","ip":"not-an-ip"}`),
		"no time":                cursorWithFields(`{"s":"last_seen","ip":"10.0.0.1"}`),
		"sessions without count": cursorWithFields(`{"s":"sessions","ip":"10.0.0.1"}`),
		"count is fractional":    cursorWithFields(`{"s":"sessions","n":1.5,"ip":"10.0.0.1"}`),
		"unknown field":          cursorWithFields(`{"s":"last_seen","t":"2026-12-05T11:00:00Z","ip":"10.0.0.1","x":1}`),
		"empty cursor":           "",
	}
	for name, cursor := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)

			requireJSONError(t, get(t, h.h, "/v1/bots?cursor="+url.QueryEscape(cursor)), 400)
		})
	}
}

func TestBotListRejectsCursorOfAnotherSort(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 60)
	first := listBots(t, h.h, "limit=10")
	if first.NextCursor == nil {
		t.Fatal("first page has no nextCursor")
	}

	rec := get(t, h.h, "/v1/bots?sort=sessions&cursor="+url.QueryEscape(*first.NextCursor))

	requireJSONError(t, rec, 400)
}

func TestBotListWalkReturnsEachBotOnce(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 120)

	seen := make(map[string]int)
	for _, ip := range flatten(walkBots(t, h.h, "limit=7")) {
		seen[ip]++
	}

	if len(seen) != 120 {
		t.Errorf("distinct bots across pages = %d, want 120", len(seen))
	}
	for ip, n := range seen {
		if n != 1 {
			t.Errorf("bot %s appears %d times, want once", ip, n)
		}
	}
}

func TestBotListLastPageHasNullNextCursor(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 120)
	pages := walkBots(t, h.h, "limit=50")
	if len(pages) != 3 || len(pages[0]) != 50 || len(pages[2]) != 20 {
		t.Fatalf("page sizes = %d pages, want 50, 50, 20", len(pages))
	}

	first := listBots(t, h.h, "limit=50")
	second := listBots(t, h.h, "limit=50&cursor="+url.QueryEscape(*first.NextCursor))
	if second.NextCursor == nil {
		t.Fatal("second page has no nextCursor")
	}
	last := okBody(t, get(t, h.h, "/v1/bots?limit=50&cursor="+url.QueryEscape(*second.NextCursor)))

	if !strings.Contains(string(last), `"nextCursor":null`) {
		t.Errorf("last page body = %s, want \"nextCursor\":null", last)
	}
}

func TestBotListCursorIgnoresSessionsAddedBetweenPages(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 120)
	expected := flatten(walkBots(t, h.h, "limit=50"))
	first := listBots(t, h.h, "limit=50")

	// A bot starts a session now. It is listed before the cursor, so it must not show up on the
	// following pages, and no bot may be repeated or skipped. The clock moves on so that no cached
	// page answers the walk.
	seed(t, h.mem, simpleSession(1000, "10.0.1.1", testNow))
	h.clk.Advance(61 * time.Second)
	var rest [][]botJSON
	cursor := *first.NextCursor
	for i := 0; i < 1000; i++ {
		page := listBots(t, h.h, "limit=50&cursor="+url.QueryEscape(cursor))
		rest = append(rest, page.Items)
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
	}

	if got := flatten(rest); fmt.Sprint(got) != fmt.Sprint(expected[50:]) {
		t.Errorf("pages after the first = %v\nwant %v", got, expected[50:])
	}
}

func TestBotListItemShowsFiveMostRecentUsernames(t *testing.T) {
	h := newHarness(t)
	var sessions []fixtureSession
	for i := 1; i <= 20; i++ {
		sessions = append(sessions, fixtureSession{
			n:        i,
			ip:       "203.0.113.7",
			started:  minutesBefore(100 - i),
			stage:    store.StagePing,
			username: ptr(fmt.Sprintf("user%02d", i)),
			events:   []fixtureEvent{{at: minutesBefore(100 - i), kind: "handshake"}},
		})
	}
	seed(t, h.mem, sessions...)

	body := listBots(t, h.h, "")

	want := []string{"user20", "user19", "user18", "user17", "user16"}
	if len(body.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(body.Items))
	}
	if fmt.Sprint(body.Items[0].Usernames) != fmt.Sprint(want) {
		t.Errorf("usernames = %v, want the five most recent %v", body.Items[0].Usernames, want)
	}
}

func TestBotListItemWithoutUsernamesHasEmptyArray(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(2)))

	body := listBots(t, h.h, "")

	if len(body.Items) != 1 || body.Items[0].Usernames == nil {
		t.Errorf("usernames = nil, want an empty array")
	}
}

func TestBotListEmptyStoreReturnsEmptyItems(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/bots")

	body := okBody(t, rec)
	if !strings.Contains(string(body), `"items":[]`) {
		t.Errorf("body = %s, want an empty items array", body)
	}
	if !strings.Contains(string(body), `"nextCursor":null`) {
		t.Errorf("body = %s, want nextCursor null", body)
	}
}

func TestBotListGeneratedAtIsTheFetchTime(t *testing.T) {
	h := newHarness(t)

	body := decodeBotList(t, okBody(t, get(t, h.h, "/v1/bots")))

	if want := "2026-12-05T12:00:00Z"; body.GeneratedAt != want {
		t.Errorf("generatedAt = %q, want %q", body.GeneratedAt, want)
	}
}

func TestBotListCachesIdenticalRequestsForSixtySeconds(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 3)

	get(t, h.h, "/v1/bots?stage=ping")
	h.clk.Advance(20 * time.Second)
	rec := get(t, h.h, "/v1/bots?stage=ping")

	requireStatus(t, rec, 200)
	if n := h.spy.listCalls.Load(); n != 1 {
		t.Errorf("ListBots calls = %d, want 1 for two identical requests within 60 seconds", n)
	}
}

func TestBotListCacheTreatsDefaultParametersAsExplicit(t *testing.T) {
	h := newHarness(t)
	seedManyBots(t, h.mem, 3)

	get(t, h.h, "/v1/bots")
	get(t, h.h, "/v1/bots?sort=last_seen&limit=50")

	if n := h.spy.listCalls.Load(); n != 1 {
		t.Errorf("ListBots calls = %d, want 1: defaults and explicit values are the same request", n)
	}
}

func TestBotListRefetchesAfterSixtySeconds(t *testing.T) {
	h := newHarness(t)
	get(t, h.h, "/v1/bots")
	h.clk.Advance(60 * time.Second)

	get(t, h.h, "/v1/bots")

	if n := h.spy.listCalls.Load(); n != 2 {
		t.Errorf("ListBots calls = %d, want 2 once the entry is exactly 60 seconds old", n)
	}
}

func TestInvalidBotListRequestDoesNotReachStore(t *testing.T) {
	h := newHarness(t)

	requireJSONError(t, get(t, h.h, "/v1/bots?limit=0"), 400)
	requireJSONError(t, get(t, h.h, "/v1/bots?limit=0"), 400)

	if n := h.spy.listCalls.Load(); n != 0 {
		t.Errorf("ListBots calls = %d, want 0: validation happens before the cache", n)
	}
}

func TestBotListStoreFailureIs503WithoutLeakingError(t *testing.T) {
	h := newHarness(t)
	h.spy.fail = errStoreDown

	rec := get(t, h.h, "/v1/bots")

	requireJSONError(t, rec, 503)
	if strings.Contains(rec.Body.String(), "hunter2") {
		t.Errorf("503 body leaks the store error: %s", rec.Body.String())
	}
}
