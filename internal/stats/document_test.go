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
