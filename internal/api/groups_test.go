package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// groupsBody is the decoded document of GET /v1/groups.
type groupsBody struct {
	GeneratedAt string           `json:"generatedAt"`
	By          string           `json:"by"`
	Items       []map[string]any `json:"items"`
}

// listGroups requests the group list with the given query string and returns the decoded document.
func listGroups(t *testing.T, h http.Handler, query string) groupsBody {
	t.Helper()
	rec := get(t, h, "/v1/groups?"+query)
	requireStatus(t, rec, 200)
	var body groupsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("group body: %v; body = %s", err, rec.Body.String())
	}
	return body
}

// seedNetworkFixture writes two bots of ASN 64500 and one bot of ASN 64501, all seen within the last
// hour, with the usernames and addresses that must never appear in a group response.
func seedNetworkFixture(t *testing.T, h *harness) {
	t.Helper()
	asn := func(n int32) *store.Geo { return &store.Geo{ASN: &n} }
	seed(t, h.mem,
		fixtureSession{n: 1, ip: "203.0.113.7", started: minutesBefore(50), stage: store.StagePayload,
			username: ptr("secretUser42"), geo: asn(64500), events: []fixtureEvent{{at: minutesBefore(50), kind: "handshake"}}},
		fixtureSession{n: 2, ip: "203.0.113.8", started: minutesBefore(40), stage: store.StagePing,
			geo: asn(64500), events: []fixtureEvent{{at: minutesBefore(40), kind: "handshake"}}},
		fixtureSession{n: 3, ip: "198.51.100.9", started: minutesBefore(30), stage: store.StageLogin,
			geo: asn(64501), events: []fixtureEvent{{at: minutesBefore(30), kind: "handshake"}}},
	)
}

func TestGroupsRejectsMissingOrInvalidParameters(t *testing.T) {
	queries := []string{
		"",
		"by=org",
		"by=asn&sort=name",
		"by=asn&limit=0",
		"by=asn&limit=101",
		"by=asn&limit=abc",
		"by=asn&by=country",
		"by=asn&sort=bots&sort=bots",
		"by=asn&limit=5&limit=5",
		"by=PROTOCOL",
	}
	for _, q := range queries {
		t.Run(q, func(t *testing.T) {
			h := newHarness(t)
			requireJSONError(t, get(t, h.h, "/v1/groups?"+q), 400)
			if n := h.spy.groupCalls.Load(); n != 0 {
				t.Errorf("Groups calls = %d, want 0: validation happens before the store", n)
			}
		})
	}
}

func TestGroupsDefaultsToBotsSortAndFiftyItems(t *testing.T) {
	h := newHarness(t)
	listGroups(t, h.h, "by=asn")

	got := h.spy.lastGroupFilter()
	if got.Sort != store.GroupSortBots || got.Limit != 50 || got.By != store.GroupByASN {
		t.Errorf("store filter = %+v, want by asn, sort bots, limit 50", got)
	}
}

func TestGroupsAcceptsProtocolAndSplitsAsGrouping(t *testing.T) {
	h := newHarness(t)
	listGroups(t, h.h, "by=protocol")
	if got := h.spy.lastGroupFilter().By; got != store.GroupByProtocol {
		t.Errorf("store grouping = %q, want protocol", got)
	}
}

func TestGroupsAcceptsLimitBoundaries(t *testing.T) {
	h := newHarness(t)
	listGroups(t, h.h, "by=country&limit=1")
	if got := h.spy.lastGroupFilter().Limit; got != 1 {
		t.Errorf("limit 1 reached the store as %d", got)
	}
	listGroups(t, h.h, "by=country&limit=100")
	if got := h.spy.lastGroupFilter().Limit; got != 100 {
		t.Errorf("limit 100 reached the store as %d", got)
	}
}

func TestBotListAsnFilterReachesStoreAsValue(t *testing.T) {
	h := newHarness(t)
	get(t, h.h, "/v1/bots?asn=64500")
	if got := h.spy.lastBotFilter().ASN; got != 64500 {
		t.Errorf("ASN filter = %d, want 64500", got)
	}
}

func TestBotListRejectsInvalidAsn(t *testing.T) {
	for _, q := range []string{"asn=0", "asn=-1", "asn=AS64500", "asn=2147483648", "asn=64500&asn=64501"} {
		t.Run(q, func(t *testing.T) {
			h := newHarness(t)
			requireJSONError(t, get(t, h.h, "/v1/bots?"+q), 400)
			if n := h.spy.listCalls.Load(); n != 0 {
				t.Errorf("ListBots calls = %d, want 0", n)
			}
		})
	}
}

// filterCase is one value of a bot-list session filter and whether it must be accepted.
type filterCase struct {
	query string
	ok    bool
}

func TestBotListSessionFilterValidation(t *testing.T) {
	long := func(n int, c string) string { return strings.Repeat(c, n) }
	cases := []filterCase{
		{"protocol=100001", false},
		{"protocol=-2", false},
		{"protocol=76a", false},
		{"protocol=763&protocol=767", false},
		{"protocol=-1", true},
		{"protocol=100000", true},
		{"brand=" + long(33, "a"), false},
		{"brand=van%20illa", false},
		{"brand=" + long(32, "a"), true},
		{"brand=Vanilla", true},
		{"brand=fabric&brand=vanilla", false},
		{"username=" + long(17, "a"), false},
		{"username=a-b", false},
		{"username=" + long(16, "a"), true},
		{"username=admin&username=root", false},
		{"server=play%20example.net", false},
		{"server=play%0Aexample.net", false},
		{"server=" + long(256, "a"), false},
		{"server=" + long(255, "a"), true},
		{"server=a&server=b", false},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			h := newHarness(t)
			rec := get(t, h.h, "/v1/bots?"+c.query)
			if c.ok {
				requireStatus(t, rec, 200)
				if n := h.spy.listCalls.Load(); n != 1 {
					t.Errorf("ListBots calls = %d, want 1: the value reaches the store", n)
				}
				return
			}
			requireJSONError(t, rec, 400)
			if n := h.spy.listCalls.Load(); n != 0 {
				t.Errorf("ListBots calls = %d, want 0: validation happens before the store", n)
			}
		})
	}
}

func TestBotListBrandReachesStoreLowerCased(t *testing.T) {
	h := newHarness(t)
	get(t, h.h, "/v1/bots?brand=Vanilla&username=Admin&server=Play.Example.NET&protocol=763")

	f := h.spy.lastBotFilter()
	if f.Brand != "vanilla" || f.Username != "admin" || f.Server != "play.example.net" || f.Protocol != "763" {
		t.Errorf("store filter = brand %q, username %q, server %q, protocol %q; want lower-cased values and canonical protocol",
			f.Brand, f.Username, f.Server, f.Protocol)
	}
}

func TestGroupsResponseCacheControlIsSixtySeconds(t *testing.T) {
	h := newHarness(t)
	rec := get(t, h.h, "/v1/groups?by=asn")
	requireStatus(t, rec, 200)
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=60" {
		t.Errorf("Cache-Control = %q, want public, max-age=60", got)
	}
}

func TestGroupsAllowOriginOnlyForAllowlistedOrigin(t *testing.T) {
	h := newHarness(t)
	if got := get(t, h.h, "/v1/groups?by=asn", "Origin", testOrigin).Header().Get("Access-Control-Allow-Origin"); got != testOrigin {
		t.Errorf("allow-origin for the website = %q, want %q", got, testOrigin)
	}
	if got := get(t, h.h, "/v1/groups?by=asn", "Origin", "https://example.net").Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("allow-origin for another origin = %q, want none", got)
	}
}

func TestGroupsSameKeyWithinSixtySecondsIsOneComputation(t *testing.T) {
	h := newHarness(t)
	seedNetworkFixture(t, h)

	listGroups(t, h.h, "by=asn&sort=bots")
	h.clk.Advance(20 * time.Second)
	listGroups(t, h.h, "sort=bots&by=asn")

	if n := h.spy.groupCalls.Load(); n != 1 {
		t.Errorf("Groups calls = %d, want 1 for the same key within 60 seconds", n)
	}
}

func TestGroupsRecomputesAfterSixtySeconds(t *testing.T) {
	h := newHarness(t)
	seedNetworkFixture(t, h)

	listGroups(t, h.h, "by=asn")
	h.clk.Advance(60 * time.Second)
	listGroups(t, h.h, "by=asn")

	if n := h.spy.groupCalls.Load(); n != 2 {
		t.Errorf("Groups calls = %d, want 2 once the entry is exactly 60 seconds old", n)
	}
}

func TestGroupsConcurrentRequestsShareOneComputation(t *testing.T) {
	h := newHarness(t)
	seedNetworkFixture(t, h)
	gate := make(chan struct{})
	h.spy.gate = gate

	const callers = 4
	var wg sync.WaitGroup
	generated := make([]string, callers)
	statuses := make([]int, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := get(t, h.h, "/v1/groups?by=asn")
			statuses[i] = rec.Code
			generated[i] = decodeGeneratedAt(rec.Body.Bytes())
		}(i)
	}
	close(gate)
	wg.Wait()

	if n := h.spy.groupCalls.Load(); n != 1 {
		t.Errorf("Groups calls = %d, want 1 for concurrent requests of one key", n)
	}
	for i := range statuses {
		if statuses[i] != 200 || generated[i] != generated[0] {
			t.Errorf("caller %d: status %d, generatedAt %q; want 200 and %q", i, statuses[i], generated[i], generated[0])
		}
	}
}

func TestGroupsServeLastGoodResultWhenRefreshFails(t *testing.T) {
	h := newHarness(t)
	seedNetworkFixture(t, h)

	first := listGroups(t, h.h, "by=asn")
	h.clk.Advance(61 * time.Second)
	h.spy.fail = errStoreDown

	rec := get(t, h.h, "/v1/groups?by=asn")
	requireStatus(t, rec, 200)
	if got := decodeGeneratedAt(rec.Body.Bytes()); got != first.GeneratedAt {
		t.Errorf("stale generatedAt = %q, want the original %q", got, first.GeneratedAt)
	}
}

func TestGroupsAnswer503WithoutLastGoodResult(t *testing.T) {
	h := newHarness(t)
	h.spy.fail = errStoreDown

	rec := get(t, h.h, "/v1/groups?by=asn")

	requireJSONError(t, rec, 503)
	if strings.Contains(rec.Body.String(), "hunter2") {
		t.Errorf("503 body leaks the store error: %s", rec.Body.String())
	}
}

func TestGroupsResponseHasExactlyTheDocumentedKeysAndNoBotText(t *testing.T) {
	h := newHarness(t)
	seedNetworkFixture(t, h)

	rec := get(t, h.h, "/v1/groups?by=asn")
	requireStatus(t, rec, 200)
	doc := decodeObject(t, rec)
	wantDoc := []string{"by", "generatedAt", "items"}
	assertKeys(t, "document", doc, wantDoc)

	body := rec.Body.String()
	for _, leak := range []string{"203.0.113.7", "203.0.113.8", "198.51.100.9", "secretUser42"} {
		if strings.Contains(body, leak) {
			t.Errorf("group response contains %q: %s", leak, body)
		}
	}

	items := doc["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2 networks", len(items))
	}
	wantItem := []string{"asn", "asOrg", "bots", "country", "firstSeen", "key", "lastSeen", "maxStage", "protocolVersion", "sessions"}
	for _, it := range items {
		assertKeys(t, "item", it.(map[string]any), wantItem)
	}
}

func TestGroupsByProtocolShowsVersionAndUnknownBucket(t *testing.T) {
	h := newHarness(t)
	v763, v767 := "763", "767"
	seed(t, h.mem,
		fixtureSession{n: 1, ip: "203.0.113.7", started: minutesBefore(50), stage: store.StagePayload,
			protocol: &v763, events: []fixtureEvent{{at: minutesBefore(50), kind: "handshake"}}},
		fixtureSession{n: 2, ip: "203.0.113.7", started: minutesBefore(40), stage: store.StagePing,
			protocol: &v767, events: []fixtureEvent{{at: minutesBefore(40), kind: "handshake"}}},
		fixtureSession{n: 3, ip: "198.51.100.9", started: minutesBefore(30), stage: store.StagePing,
			events: []fixtureEvent{{at: minutesBefore(30), kind: "handshake"}}},
	)

	body := listGroups(t, h.h, "by=protocol")
	keys := make([]string, 0, len(body.Items))
	for _, it := range body.Items {
		keys = append(keys, it["key"].(string))
	}
	sort.Strings(keys)
	if fmt.Sprint(keys) != "[763 767 unknown]" {
		t.Fatalf("keys = %v, want [763 767 unknown]", keys)
	}
	for _, it := range body.Items {
		if it["key"] == "763" && it["protocolVersion"] != float64(763) {
			t.Errorf("763 protocolVersion = %v, want 763", it["protocolVersion"])
		}
		if it["key"] == "unknown" && it["protocolVersion"] != nil {
			t.Errorf("unknown protocolVersion = %v, want null", it["protocolVersion"])
		}
	}
}

func TestGroupBotViewsShareTheBoundedCache(t *testing.T) {
	h := newHarness(t)
	seedNetworkFixture(t, h)

	for i := 0; i < 256; i++ {
		get(t, h.h, fmt.Sprintf("/v1/bots?q=k%03d", i))
	}
	// The group key is the 257th key; it evicts k000, the least recently used bot view.
	listGroups(t, h.h, "by=asn")
	if n := h.spy.groupCalls.Load(); n != 1 {
		t.Fatalf("Groups calls = %d after the first group request, want 1", n)
	}
	get(t, h.h, "/v1/bots?q=k000")
	if n := h.spy.listCalls.Load(); n != 257 {
		t.Errorf("ListBots calls = %d, want 257: the evicted bot view is computed again", n)
	}

	listGroups(t, h.h, "by=asn")
	if n := h.spy.groupCalls.Load(); n != 1 {
		t.Errorf("Groups calls = %d, want 1: the group result is still cached", n)
	}
}

// assertKeys fails the test unless obj has exactly the keys want.
func assertKeys(t *testing.T, what string, obj map[string]any, want []string) {
	t.Helper()
	got := make([]string, 0, len(obj))
	for k := range obj {
		got = append(got, k)
	}
	sort.Strings(got)
	sort.Strings(want)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s keys = %v, want %v", what, got, want)
	}
}

// decodeGeneratedAt returns the generatedAt value of a group response, or "" when the body has none.
func decodeGeneratedAt(body []byte) string {
	var doc struct {
		GeneratedAt string `json:"generatedAt"`
	}
	_ = json.Unmarshal(body, &doc)
	return doc.GeneratedAt
}
