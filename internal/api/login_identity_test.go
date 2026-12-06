package api_test

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/activity"
	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// identityFull is a client UUID fixture. The full value and its tail must never appear in a response.
const (
	identityFull = "1a2b3c4d-1111-4222-8333-444455556666"
	identityTail = "-1111-4222-8333-444455556666"
)

// firstSessionJSON decodes the most recent session item of the bot detail at ip.
func firstSessionJSON(t *testing.T, h *harness, ip string) sessionJSON {
	t.Helper()
	body := decodeBotDetail(t, okBody(t, get(t, h.h, "/v1/bots/"+ip)))
	if len(body.RecentSessions) == 0 {
		t.Fatalf("bot %s has no recent sessions", ip)
	}
	return body.RecentSessions[0]
}

func TestSessionItemShowsEightCharacterClientUUIDAndItsKind(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(5), stage: store.StageLogin,
		clientUUID: ptr(identityFull), clientKind: ptr("offline"),
		events: []fixtureEvent{{at: minutesBefore(5), kind: "login"}},
	})

	s := firstSessionJSON(t, h, "203.0.113.7")
	if s.ClientUUID == nil || *s.ClientUUID != "1a2b3c4d" {
		t.Errorf("clientUuid = %v, want 1a2b3c4d", s.ClientUUID)
	}
	if s.ClientUUIDKind == nil || *s.ClientUUIDKind != "offline" {
		t.Errorf("clientUuidKind = %v, want offline", s.ClientUUIDKind)
	}
}

func TestSessionItemWithoutClientUUIDHasNullIdentity(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(5)))

	s := firstSessionJSON(t, h, "203.0.113.7")
	if s.ClientUUID != nil || s.ClientUUIDKind != nil {
		t.Errorf("clientUuid, clientUuidKind = %v, %v; want null, null", s.ClientUUID, s.ClientUUIDKind)
	}
}

func TestEmptyLoginNameIsServedAsEmptyStringNotNull(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(5), stage: store.StageLogin,
		username: ptr(""), events: []fixtureEvent{{at: minutesBefore(5), kind: "login"}},
	})

	s := firstSessionJSON(t, h, "203.0.113.7")
	if s.Username == nil || *s.Username != "" {
		t.Errorf("username = %v, want the empty string", s.Username)
	}
}

func TestBotListShowsTheEmptyUsernameOnceAtItsRecencyPosition(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		fixtureSession{n: 1, ip: "203.0.113.7", started: minutesBefore(9), stage: store.StageLogin,
			username: ptr(""), events: []fixtureEvent{{at: minutesBefore(9), kind: "login"}}},
		fixtureSession{n: 2, ip: "203.0.113.7", started: minutesBefore(7), stage: store.StageLogin,
			username: ptr("steve"), events: []fixtureEvent{{at: minutesBefore(7), kind: "login"}}},
		fixtureSession{n: 3, ip: "203.0.113.7", started: minutesBefore(5), stage: store.StageLogin,
			username: ptr(""), events: []fixtureEvent{{at: minutesBefore(5), kind: "login"}}},
	)

	list := decodeBotList(t, okBody(t, get(t, h.h, "/v1/bots")))
	if len(list.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(list.Items))
	}
	if got := strings.Join(list.Items[0].Usernames, "|"); got != "|steve" {
		t.Errorf("usernames = %q, want the empty name once, most recent first, then steve", got)
	}
}

func TestNoResponseContainsTheFullClientUUID(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(5), stage: store.StageLogin,
		clientUUID: ptr(identityFull), clientKind: ptr("other"),
		events: []fixtureEvent{{at: minutesBefore(5), kind: "login"}},
	})

	responses := map[string][]byte{
		"bot list":       okBody(t, get(t, h.h, "/v1/bots")),
		"bot detail":     okBody(t, get(t, h.h, "/v1/bots/203.0.113.7")),
		"activity":       okBody(t, get(t, h.h, "/v1/activity")),
		"error (bad ip)": get(t, h.h, "/v1/bots/not-an-address").Body.Bytes(),
	}
	for name, body := range responses {
		if strings.Contains(string(body), identityFull) || strings.Contains(string(body), identityTail) {
			t.Errorf("%s response contains the full client UUID: %s", name, body)
		}
	}
}

func TestActivityItemShowsClientUUIDOfItsSession(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(5), stage: store.StageLogin,
		clientUUID: ptr(identityFull), clientKind: ptr("offline"),
		events: []fixtureEvent{{at: minutesBefore(5), kind: "login"}},
	})

	body := decodeActivity(t, okBody(t, get(t, h.h, "/v1/activity")))
	if len(body.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(body.Items))
	}
	it := body.Items[0]
	if it.ClientUUID == nil || *it.ClientUUID != "1a2b3c4d" || it.ClientUUIDKind == nil || *it.ClientUUIDKind != "offline" {
		t.Errorf("activity identity = %v %v, want 1a2b3c4d offline", it.ClientUUID, it.ClientUUIDKind)
	}
}

func TestStreamBotEventCarriesClientIdentityOfTheLatestSessionWithUUID(t *testing.T) {
	t.Parallel()
	h := newStreamHarness(t, activity.Options{})
	ip := netip.MustParseAddr("203.0.113.7")
	seedStreamIdentity(t, h.st, ip)

	items, err := api.NewBotLoader(h.st, nil, api.RateLimitView{}).LoadBots(context.Background(), []netip.Addr{ip})
	if err != nil {
		t.Fatalf("LoadBots: %v", err)
	}
	w := openStream(t, h.srv.Handler(), "192.0.2.1:4000", nil)
	h.broker.Publish(ip, items[ip])
	<-w.flushes

	got := w.text()
	var ev struct {
		ClientUUID     *string `json:"clientUuid"`
		ClientUUIDKind *string `json:"clientUuidKind"`
	}
	if err := json.Unmarshal(botEventData(t, got), &ev); err != nil {
		t.Fatalf("bot event data is not valid: %v", err)
	}
	if ev.ClientUUID == nil || *ev.ClientUUID != "1a2b3c4d" {
		t.Errorf("stream clientUuid = %v, want 1a2b3c4d", ev.ClientUUID)
	}
	if ev.ClientUUIDKind == nil || *ev.ClientUUIDKind != "offline" {
		t.Errorf("stream clientUuidKind = %v, want offline", ev.ClientUUIDKind)
	}
	if strings.Contains(got, identityFull) || strings.Contains(got, identityTail) {
		t.Errorf("stream body contains the full client UUID: %s", got)
	}
}

// seedStreamIdentity stores an older session with the client UUID of identityFull and a newer one
// without a UUID. The event must take the identity of the older session.
func seedStreamIdentity(t *testing.T, st store.Store, ip netip.Addr) {
	t.Helper()
	ts := testNow.Add(-time.Minute)
	kind := "offline"
	uuid := identityFull
	older := store.SessionUpdate{SessionID: sessionID(1), IP: ip, StartedAt: ts.Add(-time.Minute), Stage: store.StageLogin,
		ClientUUID: &uuid, ClientUUIDKind: &kind}
	newer := store.SessionUpdate{SessionID: sessionID(2), IP: ip, StartedAt: ts, Stage: store.StagePing}
	b := store.Batch{
		Sessions: []store.SessionUpdate{older, newer},
		Events: []store.Event{
			{DedupKey: []byte("older"), SessionID: sessionID(1), IP: ip, Time: ts.Add(-time.Minute), Kind: "login"},
			{DedupKey: []byte("newer"), SessionID: sessionID(2), IP: ip, Time: ts, Kind: "handshake"},
		},
	}
	if _, err := st.WriteBatch(context.Background(), b); err != nil {
		t.Fatalf("seed identity: %v", err)
	}
}

func TestUnknownProtocolVersionsAreServedAsTheirDecimalText(t *testing.T) {
	for _, version := range []string{"99999", "-1", "1000000"} {
		t.Run(version, func(t *testing.T) {
			h := newHarness(t)
			seed(t, h.mem, fixtureSession{
				n: 1, ip: "203.0.113.7", started: minutesBefore(5), stage: store.StagePing,
				protocol: ptr(version), events: []fixtureEvent{{at: minutesBefore(5), kind: "handshake"}},
			})

			s := firstSessionJSON(t, h, "203.0.113.7")
			if s.ProtocolVersion == nil || *s.ProtocolVersion != version {
				t.Errorf("protocolVersion = %v, want the JSON string %q", s.ProtocolVersion, version)
			}
		})
	}
}

func TestGroupsByProtocolKeepsAVersionOfNineDigitsAndPutsLongerValuesInUnknown(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem,
		fixtureSession{n: 1, ip: "203.0.113.7", started: minutesBefore(5), stage: store.StagePing,
			protocol: ptr("99999"), events: []fixtureEvent{{at: minutesBefore(5), kind: "handshake"}}},
		fixtureSession{n: 2, ip: "203.0.113.8", started: minutesBefore(5), stage: store.StagePing,
			protocol: ptr("1234567890"), events: []fixtureEvent{{at: minutesBefore(5), kind: "handshake"}}},
	)

	var body struct {
		Items []struct {
			Key             string `json:"key"`
			ProtocolVersion *int32 `json:"protocolVersion"`
		} `json:"items"`
	}
	if err := json.Unmarshal(okBody(t, get(t, h.h, "/v1/groups?by=protocol")), &body); err != nil {
		t.Fatalf("groups body is not valid: %v", err)
	}
	found := map[string]bool{}
	for _, it := range body.Items {
		found[it.Key] = true
		if it.Key == "99999" && (it.ProtocolVersion == nil || *it.ProtocolVersion != 99999) {
			t.Errorf("group 99999 protocolVersion = %v, want the number 99999", it.ProtocolVersion)
		}
	}
	if !found["99999"] || !found["unknown"] {
		t.Errorf("group keys = %v, want 99999 and unknown", found)
	}
}
