package stats

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// emptyTopLists are the top-list keys of the statistics document.
var emptyTopLists = []string{"topCountries", "topClientBrands", "topCommands", "protocolVersions", "payloadKinds"}

// contractKeyPaths returns every JSON key path of the statistics response of design.md, "Response
// contract". Array elements are written as []. Nothing outside this list may appear in a response.
func contractKeyPaths() []string {
	return []string{
		"generatedAt",
		"range",
		"totals",
		"totals.handshakes",
		"totals.statusPings",
		"totals.loginAttempts",
		"totals.commands",
		"totals.chatMessages",
		"totals.payloads",
		"totals.uniqueSources",
		"totals.bytesIn",
		"totals.bytesOut",
		"rateLimitedSources",
		"peakBitsPerSecond",
		"linkCapacityBitsPerSecond",
		"trafficBasis",
		"simulation",
		"simulation.playersNow",
		"simulation.playersPeak",
		"simulation.points",
		"simulation.points[].t",
		"simulation.points[].players",
		"simulation.interactions",
		"simulation.interactions[].key",
		"simulation.interactions[].count",
		"series",
		"series.step",
		"series.points",
		"series.points[].t",
		"series.points[].statusPings",
		"series.points[].logins",
		"topCountries",
		"topCountries[].key",
		"topCountries[].count",
		"topClientBrands",
		"topClientBrands[].key",
		"topClientBrands[].count",
		"topCommands",
		"topCommands[].key",
		"topCommands[].count",
		"protocolVersions",
		"protocolVersions[].key",
		"protocolVersions[].count",
		"payloadKinds",
		"payloadKinds[].key",
		"payloadKinds[].count",
	}
}

// collectKeyPaths adds the path of every object key in v to out. The path of a key nested in an
// array element is written with [] in place of the index.
func collectKeyPaths(prefix string, v any, out map[string]bool) {
	switch node := v.(type) {
	case map[string]any:
		for key, child := range node {
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			out[path] = true
			collectKeyPaths(path, child, out)
		}
	case []any:
		for _, child := range node {
			collectKeyPaths(prefix+"[]", child, out)
		}
	}
}

// assertKeyPathsMatchContract serialises the document and compares its key paths with the contract.
func assertKeyPathsMatchContract(t *testing.T, doc Document) {
	t.Helper()
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("json.Marshal(document) error = %v", err)
	}
	var decoded any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(document) error = %v", err)
	}
	got := make(map[string]bool)
	collectKeyPaths("", decoded, got)

	want := contractKeyPaths()
	var missing, extra []string
	for _, key := range want {
		if !got[key] {
			missing = append(missing, key)
		}
	}
	for key := range got {
		if !slices.Contains(want, key) {
			extra = append(extra, key)
		}
	}
	slices.Sort(missing)
	slices.Sort(extra)
	if len(missing) > 0 {
		t.Errorf("JSON keys missing from the document: %q", missing)
	}
	if len(extra) > 0 {
		t.Errorf("JSON keys outside the contract in the document: %q", extra)
	}
}

// rawObject decodes a JSON object into its raw members.
func rawObject(t *testing.T, b []byte) map[string]json.RawMessage {
	t.Helper()
	var members map[string]json.RawMessage
	if err := json.Unmarshal(b, &members); err != nil {
		t.Fatalf("json.Unmarshal(%s) error = %v", b, err)
	}
	return members
}

func TestDocumentKeysMatchTheContract(t *testing.T) {
	r := mustRange(t, "7d")
	doc := mustBuild(t, newTestService(populatedProm(r), &fakeUnique{count: 42}, testNow()), r)
	assertKeyPathsMatchContract(t, doc)
}

func TestDocumentKeysMatchTheContractWhenUniqueSourcesIsNull(t *testing.T) {
	r := mustRange(t, "7d")
	doc := mustBuild(t, newTestService(populatedProm(r), &fakeUnique{err: errors.New("store down")}, testNow()), r)
	assertKeyPathsMatchContract(t, doc)
}

func TestEmptyTopListsSerialiseAsEmptyArrays(t *testing.T) {
	doc := mustBuildWith(t, newFakeProm(), mustRange(t, "7d"))
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("json.Marshal(document) error = %v", err)
	}
	members := rawObject(t, b)
	for _, list := range emptyTopLists {
		if got := string(members[list]); got != "[]" {
			t.Errorf("%s serialised as %s, want []", list, got)
		}
	}
}

func TestUniqueSourcesSerialisesAsNullWhenUnknown(t *testing.T) {
	b, err := json.Marshal(Document{})
	if err != nil {
		t.Fatalf("json.Marshal(document) error = %v", err)
	}
	totals := rawObject(t, rawObject(t, b)["totals"])
	if got := string(totals["uniqueSources"]); got != "null" {
		t.Errorf("totals.uniqueSources serialised as %s, want null", got)
	}
}

func TestSimulationSerialisesAsNullWhenAbsent(t *testing.T) {
	b, err := json.Marshal(Document{})
	if err != nil {
		t.Fatalf("json.Marshal(document) error = %v", err)
	}
	if got := string(rawObject(t, b)["simulation"]); got != "null" {
		t.Errorf("simulation serialised as %s, want null", got)
	}
}

func TestSimulationHasExactlyTheContractKeys(t *testing.T) {
	b, err := json.Marshal(Simulation{PlayersPeak: 1, Points: []SimPoint{}, Interactions: []Entry{}})
	if err != nil {
		t.Fatalf("json.Marshal(simulation) error = %v", err)
	}
	got := make([]string, 0, 4)
	for k := range rawObject(t, b) {
		got = append(got, k)
	}
	slices.Sort(got)
	if want := []string{"interactions", "playersNow", "playersPeak", "points"}; !slices.Equal(got, want) {
		t.Errorf("simulation keys = %q, want %q", got, want)
	}
}

func TestSimulationPlayersNowSerialisesAsNullWhenUnknown(t *testing.T) {
	b, err := json.Marshal(Simulation{PlayersPeak: 1, Points: []SimPoint{}, Interactions: []Entry{}})
	if err != nil {
		t.Fatalf("json.Marshal(simulation) error = %v", err)
	}
	if got := string(rawObject(t, b)["playersNow"]); got != "null" {
		t.Errorf("simulation.playersNow serialised as %s, want null", got)
	}
}

func TestSimPointKeysAreTimeAndPlayers(t *testing.T) {
	b, err := json.Marshal(SimPoint{T: "2026-12-05T12:00:00Z"})
	if err != nil {
		t.Fatalf("json.Marshal(point) error = %v", err)
	}
	members := rawObject(t, b)
	if len(members) != 2 {
		t.Errorf("simulation point keys = %d, want exactly t and players", len(members))
	}
	if got := string(members["players"]); got != "null" {
		t.Errorf("simulation point players serialised as %s, want null", got)
	}
}

func TestSimulationInteractionsSerialiseInGivenOrder(t *testing.T) {
	b, err := json.Marshal([]Entry{{Key: "mention", Count: 12}, {Key: "whisper", Count: 3}})
	if err != nil {
		t.Fatalf("json.Marshal(interactions) error = %v", err)
	}
	want := `[{"key":"mention","count":12},{"key":"whisper","count":3}]`
	if string(b) != want {
		t.Errorf("interactions serialised as %s, want %s", b, want)
	}
}
