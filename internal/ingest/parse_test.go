package ingest

import (
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

const parseSession = "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182"

var parseTime = time.Date(2026, time.December, 5, 11, 58, 1, 0, time.UTC)

// lanius returns a Loki entry whose attributes are the base attributes of a record of the given
// event, with extra applied on top. A nil value in extra removes the key.
func lanius(at time.Time, event string, extra map[string]any) loki.Entry {
	attrs := map[string]any{
		AttrEvent:     event,
		AttrAddress:   "192.0.2.10",
		AttrSessionID: parseSession,
	}
	for k, v := range extra {
		if v == nil {
			delete(attrs, k)
			continue
		}
		attrs[k] = v
	}
	raw, err := json.Marshal(map[string]any{
		"body":       event,
		"severity":   "INFO",
		"attributes": attrs,
		"resources":  map[string]any{"service.name": "lanius"},
	})
	if err != nil {
		panic(err)
	}
	return loki.Entry{Time: at, Line: string(raw)}
}

// mustParse parses an entry that must be accepted.
func mustParse(t *testing.T, e loki.Entry) parsedLine {
	t.Helper()
	p, reason := parseLine(e)
	if reason != "" {
		t.Fatalf("parseLine skipped the line with reason %q", reason)
	}
	return p
}

// wantSkip asserts that the entry is skipped with the given reason.
func wantSkip(t *testing.T, e loki.Entry, reason string) {
	t.Helper()
	if _, got := parseLine(e); got != reason {
		t.Fatalf("skip reason = %q, want %q", got, reason)
	}
}

func TestParseLineMapsHandshakeToEvent(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventHandshake, map[string]any{
		AttrIntent:          IntentStatus,
		AttrProtocolVersion: 774,
	}))

	ev := p.event
	if ev.Kind != EventHandshake {
		t.Errorf("Kind = %q, want %q", ev.Kind, EventHandshake)
	}
	if want := netip.MustParseAddr("192.0.2.10"); ev.IP != want {
		t.Errorf("IP = %v, want %v", ev.IP, want)
	}
	if ev.SessionID != parseSession {
		t.Errorf("SessionID = %q, want %q", ev.SessionID, parseSession)
	}
	if !ev.Time.Equal(parseTime) {
		t.Errorf("Time = %v, want %v", ev.Time, parseTime)
	}
	if ev.Text != nil {
		t.Errorf("Text = %q, want nil without a text attribute", *ev.Text)
	}
	if len(ev.DedupKey) != 32 {
		t.Errorf("DedupKey length = %d, want 32", len(ev.DedupKey))
	}
	if p.stage != store.StagePing {
		t.Errorf("stage = %v, want ping", p.stage)
	}
	if p.session.protocolVersion == nil || *p.session.protocolVersion != "774" {
		t.Errorf("protocol version = %v, want 774 from a JSON number", p.session.protocolVersion)
	}
}

func TestParseLineCutsTextTo256RunesAndRemovesNul(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  int // runes kept
	}{
		{name: "short text is kept", input: "hello", want: 5},
		{name: "256 runes are kept", input: strings.Repeat("b", 256), want: 256},
		{name: "longer text is cut", input: strings.Repeat("é", 400), want: 256},
		{name: "NUL bytes are removed before the cut", input: "a\x00" + strings.Repeat("b", 300), want: 256},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := mustParse(t, lanius(parseTime, EventChat, map[string]any{AttrText: tt.input}))
			if p.event.Text == nil {
				t.Fatal("Text is nil, want the cleaned text")
			}
			if got := utf8.RuneCountInString(*p.event.Text); got != tt.want {
				t.Errorf("rune count = %d, want %d", got, tt.want)
			}
			if strings.Contains(*p.event.Text, "\x00") {
				t.Error("stored text still contains a NUL byte")
			}
		})
	}
}

func TestParseLineNeverKeepsPasswordText(t *testing.T) {
	const password = "secret123"
	tests := []struct {
		name  string
		event string
		extra map[string]any
	}{
		{name: "login event", event: EventLogin, extra: map[string]any{AttrText: password}},
		{name: "command login", event: EventCommand, extra: map[string]any{AttrCommand: "login", AttrText: password}},
		{name: "command l", event: EventCommand, extra: map[string]any{AttrCommand: "l", AttrText: password}},
		{name: "command register", event: EventCommand, extra: map[string]any{AttrCommand: "register", AttrText: password}},
		{name: "command reg", event: EventCommand, extra: map[string]any{AttrCommand: "reg", AttrText: password}},
		{name: "upper case command", event: EventCommand, extra: map[string]any{AttrCommand: "/LOGIN", AttrText: password}},
		{name: "password inside the command name", event: EventCommand, extra: map[string]any{AttrCommand: "login " + password}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := mustParse(t, lanius(parseTime, tt.event, tt.extra))
			if p.event.Text != nil {
				t.Errorf("Text = %q, want nil", *p.event.Text)
			}
			for _, s := range storedStrings(p) {
				if strings.Contains(s, password) {
					t.Errorf("stored value %q contains the password", s)
				}
			}
		})
	}
}

func TestParseLineKeepsTextOfOrdinaryCommands(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventCommand, map[string]any{AttrCommand: "op", AttrText: "alice"}))
	if p.event.Text == nil || *p.event.Text != "alice" {
		t.Errorf("Text = %v, want alice for command op", p.event.Text)
	}
}

// storedStrings returns every string the parsed line would store.
func storedStrings(p parsedLine) []string {
	var out []string
	add := func(s *string) {
		if s != nil {
			out = append(out, *s)
		}
	}
	ev := p.event
	add(ev.Command)
	add(ev.Text)
	add(ev.PayloadKind)
	add(ev.PayloadSource)
	add(p.session.intent)
	add(p.session.protocolVersion)
	add(p.session.serverAddress)
	add(p.session.username)
	add(p.session.brand)
	return out
}

func TestParseLineSkipsUnknownEvent(t *testing.T) {
	wantSkip(t, lanius(parseTime, "explode", nil), ReasonUnknownEvent)
	wantSkip(t, lanius(parseTime, "", nil), ReasonUnknownEvent)
	wantSkip(t, lanius(parseTime, EventHandshake, map[string]any{AttrEvent: nil}), ReasonUnknownEvent)
}

func TestParseLineSkipsInvalidAddress(t *testing.T) {
	tests := []struct {
		name    string
		address any
	}{
		{name: "not an address", address: "not-an-ip"},
		{name: "empty", address: ""},
		{name: "zone suffix", address: "fe80::1%eth0"},
		{name: "not a string", address: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantSkip(t, lanius(parseTime, EventHandshake, map[string]any{AttrAddress: tt.address}), ReasonInvalidAddress)
		})
	}
}

func TestParseLineSkipsNonPublicAddress(t *testing.T) {
	tests := []struct {
		name    string
		address string
	}{
		{name: "IPv4 loopback", address: "127.0.0.1"},
		{name: "IPv6 loopback", address: "::1"},
		{name: "IPv4-mapped loopback", address: "::ffff:127.0.0.1"},
		{name: "IPv4 private 10/8", address: "10.0.0.5"},
		{name: "IPv4 private 172.16/12", address: "172.16.4.2"},
		{name: "IPv4 private 192.168/16", address: "192.168.1.9"},
		{name: "IPv4-mapped private", address: "::ffff:10.1.2.3"},
		{name: "IPv6 unique local fd00::/8", address: "fd12:3456::1"},
		{name: "IPv6 unique local fc00::/7", address: "fc00::1"},
		{name: "IPv4 link-local", address: "169.254.10.20"},
		{name: "IPv6 link-local", address: "fe80::1"},
		{name: "IPv4 CGNAT lower end", address: "100.64.1.1"},
		{name: "IPv4 CGNAT upper end", address: "100.127.255.254"},
		{name: "IPv4 unspecified", address: "0.0.0.0"},
		{name: "IPv6 unspecified", address: "::"},
		{name: "IPv4 multicast", address: "224.0.0.251"},
		{name: "IPv6 multicast", address: "ff02::1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantSkip(t, lanius(parseTime, EventHandshake, map[string]any{AttrAddress: tt.address}), ReasonNonPublicAddress)
		})
	}
}

func TestParseLineKeepsPublicAddress(t *testing.T) {
	tests := []struct {
		name    string
		address string
		want    string // the stored form
	}{
		{name: "IPv4 public", address: "1.1.1.1", want: "1.1.1.1"},
		{name: "IPv6 public", address: "2606:4700:4700::1111", want: "2606:4700:4700::1111"},
		{name: "just below CGNAT", address: "100.63.255.255", want: "100.63.255.255"},
		{name: "just above CGNAT", address: "100.128.0.1", want: "100.128.0.1"},
		{name: "IPv4-mapped public", address: "::ffff:1.1.1.1", want: "1.1.1.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := mustParse(t, lanius(parseTime, EventHandshake, map[string]any{AttrAddress: tt.address}))
			if want := netip.MustParseAddr(tt.want); p.event.IP != want {
				t.Errorf("IP = %v, want %v", p.event.IP, want)
			}
		})
	}
}

func TestParseLineSkipsAddressThatIsNull(t *testing.T) {
	line := rawLine(
		`"lanius.event"`, `"handshake"`,
		`"client.address"`, `null`,
		`"lanius.session_id"`, `"`+parseSession+`"`,
	)
	wantSkip(t, loki.Entry{Time: parseTime, Line: line}, ReasonInvalidAddress)
}

func TestParseLineAcceptsLineWithoutAddressAsZeroAddress(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventHandshake, map[string]any{AttrAddress: nil}))
	if p.event.IP.IsValid() {
		t.Errorf("IP = %v, want the zero address when client.address is absent", p.event.IP)
	}
}

func TestParseLineReadsDisconnectWithoutAddress(t *testing.T) {
	ended := parseTime.Add(4 * time.Second)
	p := mustParse(t, lanius(ended, EventDisconnect, map[string]any{AttrAddress: nil, AttrDurationMs: 1116}))
	if p.event.IP.IsValid() {
		t.Errorf("IP = %v, want the zero address", p.event.IP)
	}
	if p.event.SessionID != parseSession {
		t.Errorf("SessionID = %q, want %q", p.event.SessionID, parseSession)
	}
	if p.session.endedAt == nil || !p.session.endedAt.Equal(ended) {
		t.Errorf("endedAt = %v, want %v", p.session.endedAt, ended)
	}
	if p.session.durationMs == nil || *p.session.durationMs != 1116 {
		t.Errorf("durationMs = %v, want 1116 from a JSON number", p.session.durationMs)
	}
}

func TestParseLineReadsDisconnectWithoutAddressDurationAsNumberOrString(t *testing.T) {
	tests := []struct {
		name  string
		value any
	}{
		{name: "JSON number", value: 1116},
		{name: "numeric string", value: "1116"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := mustParse(t, lanius(parseTime, EventDisconnect, map[string]any{AttrAddress: nil, AttrDurationMs: tt.value}))
			if p.session.durationMs == nil || *p.session.durationMs != 1116 {
				t.Errorf("durationMs = %v, want 1116", p.session.durationMs)
			}
		})
	}
}

func TestParseLineReadsProtocolVersionAsNumberOrString(t *testing.T) {
	tests := []struct {
		name  string
		value any
	}{
		{name: "JSON number", value: 776},
		{name: "string", value: "776"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := mustParse(t, lanius(parseTime, EventHandshake, map[string]any{AttrProtocolVersion: tt.value}))
			if p.session.protocolVersion == nil || *p.session.protocolVersion != "776" {
				t.Errorf("protocol version = %v, want \"776\"", p.session.protocolVersion)
			}
		})
	}
}

// TestParseLineStoresProtocolVersionAsDecimalString checks the storage form that the protocol filter
// of the bot list compares with: the decimal string of the JSON number, as the telemetry contract states.
func TestParseLineStoresProtocolVersionAsDecimalString(t *testing.T) {
	for _, version := range []int{763, 767} {
		p := mustParse(t, lanius(parseTime, EventHandshake, map[string]any{AttrProtocolVersion: version}))
		want := strconv.Itoa(version)
		if p.session.protocolVersion == nil || *p.session.protocolVersion != want {
			t.Errorf("protocol version of %d = %v, want %q", version, p.session.protocolVersion, want)
		}
	}
}

func TestParseLineStoresIPv4MappedAddressInIPv4Form(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventHandshake, map[string]any{AttrAddress: "::ffff:192.0.2.10"}))
	if want := netip.MustParseAddr("192.0.2.10"); p.event.IP != want {
		t.Errorf("IP = %v, want %v", p.event.IP, want)
	}
}

func TestParseLineSkipsInvalidSessionID(t *testing.T) {
	tests := []struct {
		name string
		id   any
	}{
		{name: "upper case", id: "9F1C2E4A-6B7D-4C1E-8A2B-3D4E5F607182"},
		{name: "not a uuid", id: "not-a-uuid"},
		{name: "one character short", id: "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f60718"},
		{name: "without dashes", id: "9f1c2e4a6b7d4c1e8a2b3d4e5f607182"},
		{name: "absent", id: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantSkip(t, lanius(parseTime, EventHandshake, map[string]any{AttrSessionID: tt.id}), ReasonInvalidSession)
		})
	}
}

func TestParseLineSkipsMalformedLines(t *testing.T) {
	tests := []struct {
		name string
		line string
	}{
		{name: "not json", line: "not json"},
		{name: "array", line: `[]`},
		{name: "null", line: `null`},
		{name: "no attributes", line: `{"body":"x"}`},
		{name: "attributes not an object", line: `{"attributes":"x"}`},
		{name: "attributes null", line: `{"attributes":null}`},
		{name: "trailing data", line: `{"attributes":{"lanius.event":"chat"}} trailing`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantSkip(t, loki.Entry{Time: parseTime, Line: tt.line}, ReasonMalformedLine)
		})
	}
}

// rawLine builds a line with the attribute keys in the given order, to test key order.
func rawLine(pairs ...string) string {
	var b strings.Builder
	b.WriteString(`{"attributes":{`)
	for i := 0; i < len(pairs); i += 2 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(pairs[i] + ":" + pairs[i+1])
	}
	b.WriteString("}}")
	return b.String()
}

func TestDedupKeyIsEqualForIdenticalLinesAndDiffersForAnyChange(t *testing.T) {
	base := lanius(parseTime, EventHandshake, map[string]any{AttrUsername: "steve"})
	baseKey := mustParse(t, base).event.DedupKey

	tests := []struct {
		name      string
		entry     loki.Entry
		wantEqual bool
	}{
		{name: "identical line", entry: lanius(parseTime, EventHandshake, map[string]any{AttrUsername: "steve"}), wantEqual: true},
		{name: "other timestamp", entry: lanius(parseTime.Add(time.Nanosecond), EventHandshake, map[string]any{AttrUsername: "steve"})},
		{name: "other session id", entry: lanius(parseTime, EventHandshake, map[string]any{AttrUsername: "steve", AttrSessionID: "3c2d1e0f-1a2b-4c3d-8e4f-5a6b7c8d9e0f"})},
		{name: "other event name", entry: lanius(parseTime, EventChat, map[string]any{AttrUsername: "steve"})},
		{name: "other attribute value", entry: lanius(parseTime, EventHandshake, map[string]any{AttrUsername: "alex"})},
		{name: "extra attribute", entry: lanius(parseTime, EventHandshake, map[string]any{AttrUsername: "steve", AttrBrand: "vanilla"})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := mustParse(t, tt.entry).event.DedupKey
			if equal := string(key) == string(baseKey); equal != tt.wantEqual {
				t.Errorf("key equal = %v, want %v", equal, tt.wantEqual)
			}
		})
	}
}

func TestDedupKeyIgnoresAttributeOrder(t *testing.T) {
	a := loki.Entry{Time: parseTime, Line: rawLine(`"lanius.event"`, `"chat"`, `"client.address"`, `"192.0.2.10"`, `"lanius.session_id"`, `"`+parseSession+`"`, `"lanius.text"`, `"hi"`)}
	b := loki.Entry{Time: parseTime, Line: rawLine(`"lanius.text"`, `"hi"`, `"lanius.session_id"`, `"`+parseSession+`"`, `"client.address"`, `"192.0.2.10"`, `"lanius.event"`, `"chat"`)}
	if string(mustParse(t, a).event.DedupKey) != string(mustParse(t, b).event.DedupKey) {
		t.Error("the same attributes in another order give another key")
	}
}

func TestParseLineMapsEventsToStages(t *testing.T) {
	tests := []struct {
		name  string
		entry loki.Entry
		want  store.Stage
	}{
		{name: "status handshake is ping", entry: lanius(parseTime, EventHandshake, map[string]any{AttrIntent: IntentStatus}), want: store.StagePing},
		{name: "handshake without intent is ping", entry: lanius(parseTime, EventHandshake, nil), want: store.StagePing},
		{name: "login handshake is login", entry: lanius(parseTime, EventHandshake, map[string]any{AttrIntent: "login"}), want: store.StageLogin},
		{name: "login event is login", entry: lanius(parseTime, EventLogin, nil), want: store.StageLogin},
		{name: "login command is login", entry: lanius(parseTime, EventCommand, map[string]any{AttrCommand: "login"}), want: store.StageLogin},
		{name: "reg command is login", entry: lanius(parseTime, EventCommand, map[string]any{AttrCommand: "reg"}), want: store.StageLogin},
		{name: "other command is chat or command", entry: lanius(parseTime, EventCommand, map[string]any{AttrCommand: "op"}), want: store.StageChatOrCommand},
		{name: "chat is chat or command", entry: lanius(parseTime, EventChat, map[string]any{AttrText: "hi"}), want: store.StageChatOrCommand},
		{name: "payload is payload", entry: lanius(parseTime, EventPayload, map[string]any{AttrPayloadKind: "jndi"}), want: store.StagePayload},
		{name: "client brand changes nothing", entry: lanius(parseTime, EventClientBrand, map[string]any{AttrBrand: "vanilla"}), want: store.StageNone},
		{name: "disconnect changes nothing", entry: lanius(parseTime, EventDisconnect, nil), want: store.StageNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mustParse(t, tt.entry).stage; got != tt.want {
				t.Errorf("stage = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseLineReadsDisconnectEndAndDuration(t *testing.T) {
	ended := parseTime.Add(4 * time.Second)
	p := mustParse(t, lanius(ended, EventDisconnect, map[string]any{AttrDurationMs: 4120}))
	if p.session.endedAt == nil || !p.session.endedAt.Equal(ended) {
		t.Fatalf("endedAt = %v, want %v", p.session.endedAt, ended)
	}
	if p.session.durationMs == nil || *p.session.durationMs != 4120 {
		t.Fatalf("durationMs = %v, want 4120", p.session.durationMs)
	}
}

func TestParseLineReadsDurationOnlyAsWholeMilliseconds(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  *int32
	}{
		{name: "JSON number", value: 4120, want: ptrInt32(4120)},
		{name: "numeric string", value: "4120", want: ptrInt32(4120)},
		{name: "fraction", value: "4120.5", want: nil},
		{name: "negative", value: -1, want: nil},
		{name: "absent", value: nil, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := mustParse(t, lanius(parseTime, EventDisconnect, map[string]any{AttrDurationMs: tt.value}))
			switch {
			case tt.want == nil && p.session.durationMs != nil:
				t.Errorf("durationMs = %d, want nil", *p.session.durationMs)
			case tt.want != nil && (p.session.durationMs == nil || *p.session.durationMs != *tt.want):
				t.Errorf("durationMs = %v, want %d", p.session.durationMs, *tt.want)
			}
		})
	}
}

func TestParseLineReadsGeoAttributes(t *testing.T) {
	tests := []struct {
		name    string
		country any
		asn     any
		wantCC  string // empty for nil
		wantASN *int32
	}{
		{name: "country is upper-cased", country: "de", asn: 64500, wantCC: "DE", wantASN: ptrInt32(64500)},
		{name: "three letters are dropped", country: "DEU", asn: nil, wantCC: ""},
		{name: "unknown is not a country", country: "unknown", asn: nil, wantCC: ""},
		{name: "ASN above int32 is dropped", country: nil, asn: "4294967295", wantASN: nil},
		{name: "ASN zero is dropped", country: nil, asn: 0, wantASN: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := mustParse(t, lanius(parseTime, EventHandshake, map[string]any{AttrCountry: tt.country, AttrASN: tt.asn}))
			var gotCC string
			var gotASN *int32
			if p.geo != nil {
				if p.geo.Country != nil {
					gotCC = *p.geo.Country
				}
				gotASN = p.geo.ASN
			}
			if gotCC != tt.wantCC {
				t.Errorf("country = %q, want %q", gotCC, tt.wantCC)
			}
			switch {
			case tt.wantASN == nil && gotASN != nil:
				t.Errorf("ASN = %d, want nil", *gotASN)
			case tt.wantASN != nil && (gotASN == nil || *gotASN != *tt.wantASN):
				t.Errorf("ASN = %v, want %d", gotASN, *tt.wantASN)
			}
		})
	}
}

func ptrInt32(v int32) *int32 { return &v }

// parsedIdentity is the client identity of a parsed line as the tests compare it.
func parsedIdentity(p parsedLine) (uuid, kind *string) {
	return p.session.clientUUID, p.session.clientUUIDKind
}

func TestParseLineKeepsEmptyLoginName(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventLogin, map[string]any{AttrUsername: ""}))
	if p.session.username == nil {
		t.Fatal("username = nil, want the empty string")
	}
	if *p.session.username != "" {
		t.Errorf("username = %q, want the empty string", *p.session.username)
	}
}

func TestParseLineStoresNoLoginNameWhenTheAttributeIsAbsent(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventHandshake, nil))
	if p.session.username != nil {
		t.Errorf("username = %q, want nil", *p.session.username)
	}
}

func TestParseLineStoresNoLoginNameWhenTheAttributeIsNotAString(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventLogin, map[string]any{AttrUsername: 42}))
	if p.session.username != nil {
		t.Errorf("username = %q, want nil", *p.session.username)
	}
}

func TestParseLineStoresClientUUIDInLowerCaseWithItsKind(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventLogin, map[string]any{
		AttrClientUUID:     "1A2B3C4D-1111-4222-8333-444455556666",
		AttrClientUUIDKind: "offline",
	}))
	uuid, kind := parsedIdentity(p)
	if uuid == nil || *uuid != "1a2b3c4d-1111-4222-8333-444455556666" {
		t.Errorf("client UUID = %v, want the lower-case UUID", uuid)
	}
	if kind == nil || *kind != "offline" {
		t.Errorf("client UUID kind = %v, want offline", kind)
	}
}

func TestParseLineDropsMalformedClientUUIDAndItsKind(t *testing.T) {
	cases := []struct {
		name  string
		value any
	}{
		{name: "not a UUID", value: "not-a-uuid"},
		{name: "33 characters", value: "1a2b3c4d-1111-4222-8333-44445555666"},
		{name: "no hyphens", value: "1a2b3c4d111142228333444455556666"},
		{name: "non-hex character", value: "1a2b3c4d-1111-4222-8333-44445555666g"},
		{name: "JSON number", value: 12345},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := mustParse(t, lanius(parseTime, EventLogin, map[string]any{
				AttrClientUUID:     c.value,
				AttrClientUUIDKind: "offline",
			}))
			uuid, kind := parsedIdentity(p)
			if uuid != nil || kind != nil {
				t.Errorf("client UUID, kind = %v, %v; want nil, nil", uuid, kind)
			}
		})
	}
}

func TestParseLineDropsUnknownClientUUIDKindAndKeepsTheUUID(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventLogin, map[string]any{
		AttrClientUUID:     "1a2b3c4d-1111-4222-8333-444455556666",
		AttrClientUUIDKind: "mojang",
	}))
	uuid, kind := parsedIdentity(p)
	if uuid == nil || *uuid != "1a2b3c4d-1111-4222-8333-444455556666" {
		t.Errorf("client UUID = %v, want the UUID", uuid)
	}
	if kind != nil {
		t.Errorf("client UUID kind = %q, want nil", *kind)
	}
}

func TestParseLineDropsClientUUIDKindWithoutAValidUUID(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventLogin, map[string]any{AttrClientUUIDKind: "offline"}))
	uuid, kind := parsedIdentity(p)
	if uuid != nil || kind != nil {
		t.Errorf("client UUID, kind = %v, %v; want nil, nil", uuid, kind)
	}
}

// TestParseLineKeepsUnknownProtocolVersionsAsDecimalText locks the storage form of versions that no
// name or range covers: they are stored as their decimal text and never dropped (design.md, decision 6).
func TestParseLineKeepsUnknownProtocolVersionsAsDecimalText(t *testing.T) {
	for _, version := range []int{99999, -1, 1000000} {
		p := mustParse(t, lanius(parseTime, EventHandshake, map[string]any{AttrProtocolVersion: version}))
		want := strconv.Itoa(version)
		if p.session.protocolVersion == nil || *p.session.protocolVersion != want {
			t.Errorf("protocol version of %d = %v, want %q", version, p.session.protocolVersion, want)
		}
	}
}
