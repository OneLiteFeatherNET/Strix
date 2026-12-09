package api_test

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/stats"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// requireKeys fails the test unless obj has exactly the wanted keys. Missing and unexpected keys are
// both reported.
func requireKeys(t *testing.T, what string, obj map[string]any, want ...string) {
	t.Helper()
	wantSet := make(map[string]bool, len(want))
	var missing, extra []string
	for _, k := range want {
		wantSet[k] = true
		if _, ok := obj[k]; !ok {
			missing = append(missing, k)
		}
	}
	for k := range obj {
		if !wantSet[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Errorf("%s keys: missing %v, unexpected %v", what, missing, extra)
	}
}

// decodeAny decodes the body of rec into a generic value, so that the test sees the JSON keys.
func decodeAny(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("body is not a JSON object: %v; body = %s", err, body)
	}
	return out
}

// objectAt returns the first object of the array under key, or fails the test.
func objectAt(t *testing.T, obj map[string]any, key string) map[string]any {
	t.Helper()
	list, ok := obj[key].([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("%s is not a non-empty array: %v", key, obj[key])
	}
	first, ok := list[0].(map[string]any)
	if !ok {
		t.Fatalf("%s[0] is not an object: %v", key, list[0])
	}
	return first
}

// nested returns the object under key of obj, or fails the test.
func nested(t *testing.T, obj map[string]any, key string) map[string]any {
	t.Helper()
	child, ok := obj[key].(map[string]any)
	if !ok {
		t.Fatalf("%s is not an object: %v", key, obj[key])
	}
	return child
}

func TestStatisticsKeysMatchContract(t *testing.T) {
	h := newHarness(t)
	h.stats.fn = func(_ context.Context, r stats.RangeSpec) (stats.Document, error) {
		entry := []stats.Entry{{Key: "DE", Count: 1}}
		return stats.Document{
			GeneratedAt:      testNow.Format(time.RFC3339),
			Range:            r.Name,
			Totals:           stats.Totals{UniqueSources: ptr(int64(1))},
			Series:           stats.Series{Step: r.StepName, Points: []stats.Point{{T: testNow.Format(time.RFC3339)}}},
			TopCountries:     entry,
			TopClientBrands:  entry,
			TopCommands:      entry,
			ProtocolVersions: entry,
			PayloadKinds:     entry,
		}, nil
	}

	top := decodeAny(t, okBody(t, get(t, h.h, "/v1/stats?range=7d")))

	requireKeys(t, "statistics", top, "generatedAt", "range", "totals", "series",
		"topCountries", "topClientBrands", "topCommands", "protocolVersions", "payloadKinds",
		"rateLimitedSources", "peakBitsPerSecond", "linkCapacityBitsPerSecond", "trafficBasis", "simulation")
	requireKeys(t, "totals", nested(t, top, "totals"), "handshakes", "statusPings", "loginAttempts",
		"commands", "chatMessages", "payloads", "uniqueSources", "bytesIn", "bytesOut")
	series := nested(t, top, "series")
	requireKeys(t, "series", series, "step", "points")
	requireKeys(t, "series point", objectAt(t, series, "points"), "t", "statusPings", "logins")
	for _, key := range []string{"topCountries", "topClientBrands", "topCommands", "protocolVersions", "payloadKinds"} {
		requireKeys(t, key+" entry", objectAt(t, top, key), "key", "count")
	}
}

// seedDetailBot stores one bot with a session that has a username, geo data, a chat event and a
// disconnect, so that every key of the bot and session items is present.
func seedDetailBot(t *testing.T, h *harness) {
	t.Helper()
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(5), stage: store.StageChatOrCommand,
		username: ptr("steve"), brand: ptr("vanilla"), server: ptr("play.example.net"),
		protocol: ptr("774"), intent: ptr("login"),
		ended: ptr(minutesBefore(4)), duration: ptr(int32(4120)),
		geo: &store.Geo{ASN: ptr(int32(64500)), ASOrg: ptr("Example Hosting"), Country: ptr("DE")},
		events: []fixtureEvent{
			{at: minutesBefore(5), kind: "handshake"},
			{at: minutesBefore(5), kind: "chat", text: ptr("hi")},
			{at: minutesBefore(4), kind: "disconnect"},
		},
	})
}

func TestBotListKeysMatchContract(t *testing.T) {
	h := newHarness(t)
	seedDetailBot(t, h)

	top := decodeAny(t, okBody(t, get(t, h.h, "/v1/bots")))

	requireKeys(t, "bot list", top, "generatedAt", "items", "nextCursor")
	requireKeys(t, "bot item", objectAt(t, top, "items"), "ip", "asn", "asOrg", "country", "firstSeen",
		"lastSeen", "sessions", "maxStage", "lastBrand", "usernames", "rateLimited", "rateLimitedSince", "rateLimitedUntil", "rateLimitOffenses", "bytesIn", "bytesOut", "lat", "lon")
}

func TestBotDetailKeysMatchContract(t *testing.T) {
	h := newHarness(t)
	seedDetailBot(t, h)

	top := decodeAny(t, okBody(t, get(t, h.h, "/v1/bots/203.0.113.7")))

	requireKeys(t, "bot detail", top, "generatedAt", "ip", "asn", "asOrg", "country", "firstSeen",
		"lastSeen", "sessions", "maxStage", "lastBrand", "usernames", "rateLimited", "rateLimitedSince", "rateLimitedUntil", "rateLimitOffenses", "bytesIn", "bytesOut", "lat", "lon", "recentSessions")
	session := objectAt(t, top, "recentSessions")
	requireKeys(t, "session item", session, "sessionId", "startedAt", "endedAt", "durationMs",
		"protocolVersion", "intent", "serverAddress", "username", "brand", "clientUuid", "clientUuidKind",
		"stage", "bytesIn", "bytesOut", "events")
	requireKeys(t, "event item", objectAt(t, session, "events"), "t", "event", "command", "text",
		"payloadKind", "payloadSource")
}

func TestActivityItemKeysMatchContract(t *testing.T) {
	h := newHarness(t)
	seedDetailBot(t, h)

	top := decodeAny(t, okBody(t, get(t, h.h, "/v1/activity")))

	requireKeys(t, "activity", top, "generatedAt", "items")
	requireKeys(t, "activity item", objectAt(t, top, "items"), "sessionId", "startedAt", "endedAt",
		"durationMs", "protocolVersion", "intent", "serverAddress", "username", "brand", "clientUuid",
		"clientUuidKind", "stage", "bytesIn", "bytesOut", "ip", "country", "asn", "asOrg", "lat", "lon")
}

func TestAbsentSessionValuesAreNullNotOmitted(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(5), stage: store.StagePing,
		events: []fixtureEvent{{at: minutesBefore(5), kind: "handshake"}},
	})

	session := objectAt(t, decodeAny(t, okBody(t, get(t, h.h, "/v1/bots/203.0.113.7"))), "recentSessions")
	event := objectAt(t, session, "events")

	for _, key := range []string{"endedAt", "durationMs", "protocolVersion", "intent", "serverAddress", "username", "brand", "clientUuid", "clientUuidKind"} {
		if v, ok := session[key]; !ok || v != nil {
			t.Errorf("session %s = %v (present %v), want null present", key, v, ok)
		}
	}
	for _, key := range []string{"command", "text", "payloadKind", "payloadSource"} {
		if v, ok := event[key]; !ok || v != nil {
			t.Errorf("event %s = %v (present %v), want null present", key, v, ok)
		}
	}
}
