package ingest

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// Reasons a line is skipped. They are the keys of CycleResult.Skipped. The line content is never
// logged with them.
const (
	ReasonUnknownEvent     = "unknown_event"
	ReasonInvalidAddress   = "invalid_address"
	ReasonInvalidSession   = "invalid_session"
	ReasonMalformedLine    = "malformed_line"
	ReasonSuppressed       = "suppressed"
	ReasonOrphanSession    = "orphan_session"
	ReasonNonPublicAddress = "non_public_address"
)

// Reasons a value of a stored line is dropped. The line itself is still stored. They are the keys of
// CycleResult.Dropped, and the value is never logged with them.
const (
	ReasonInvalidClientUUID     = "invalid_client_uuid"
	ReasonInvalidClientUUIDKind = "invalid_client_uuid_kind"
	ReasonInvalidBytesIn        = "invalid_bytes_in"
	ReasonInvalidBytesOut       = "invalid_bytes_out"
)

// intentLogin is the handshake intent of a login handshake (design decision 2 counts it as
// loginAttempts). The contract file does not name it yet.
const intentLogin = "login"

// maxTextRunes is the length the stored text is cut to (bot-profiles spec).
const maxTextRunes = 256

// parsedLine is one accepted line, ready for the batch of its page.
type parsedLine struct {
	event   store.Event
	stage   store.Stage
	session sessionFacts
	geo     *store.Geo // nil when the line carries no geo attribute
	dropped []string   // reasons of the identity values that were dropped, see Reason constants
}

// sessionFacts are the values a line contributes to its session update.
type sessionFacts struct {
	intent          *string
	protocolVersion *string
	serverAddress   *string
	username        *string
	brand           *string
	clientUUID      *string // canonical lowercase; set together with clientUUIDKind by a line with a valid UUID
	clientUUIDKind  *string
	endedAt         *time.Time // set by a disconnect line only
	durationMs      *int32     // set by a disconnect line only, may be nil
	bytesIn         *int64     // set by a disconnect line only, nil when absent or invalid
	bytesOut        *int64     // set by a disconnect line only, nil when absent or invalid
}

// parseLine maps one raw Loki line to a record. When the line does not match the data model it
// returns the skip reason instead. The reason never carries line content.
func parseLine(e loki.Entry) (parsedLine, string) {
	var top struct {
		Attributes map[string]any `json:"attributes"`
	}
	dec := json.NewDecoder(strings.NewReader(e.Line))
	dec.UseNumber()
	if err := dec.Decode(&top); err != nil || top.Attributes == nil {
		return parsedLine{}, ReasonMalformedLine
	}
	if _, err := dec.Token(); err != io.EOF {
		return parsedLine{}, ReasonMalformedLine
	}
	attrs := top.Attributes

	event, ok := stringValue(attrs, AttrEvent)
	if !ok || !knownEvent(event) {
		return parsedLine{}, ReasonUnknownEvent
	}
	addr, ok := addressValue(attrs)
	if !ok {
		return parsedLine{}, ReasonInvalidAddress
	}
	if addr.IsValid() && !publicAddress(addr) {
		return parsedLine{}, ReasonNonPublicAddress
	}
	sid, ok := stringValue(attrs, AttrSessionID)
	if !ok || !isCanonicalUUID(sid) {
		return parsedLine{}, ReasonInvalidSession
	}
	key, err := dedupKey(e.Time, sid, event, attrs)
	if err != nil {
		return parsedLine{}, ReasonMalformedLine
	}

	command, secret := commandValue(attrs)

	// Text of a password command, and of every login event, is never stored (bot-profiles spec).
	var text *string
	if event != EventLogin && !secret {
		if raw, ok := stringValue(attrs, AttrText); ok {
			t := truncateText(cleanString(raw))
			text = &t
		}
	}

	intent := optionalString(attrs, AttrIntent)
	ev := store.Event{
		DedupKey:      key,
		SessionID:     sid,
		IP:            addr,
		Time:          e.Time.UTC(),
		Kind:          event,
		Command:       command,
		Text:          text,
		PayloadKind:   optionalString(attrs, AttrPayloadKind),
		PayloadSource: optionalString(attrs, AttrPayloadSource),
	}

	facts := sessionFacts{
		intent:          nonEmpty(intent),
		protocolVersion: nonEmpty(scalarString(attrs, AttrProtocolVersion)),
		serverAddress:   nonEmpty(optionalString(attrs, AttrServerAddress)),
		username:        optionalString(attrs, AttrUsername), // "" is a name; only an absent value is no name
		brand:           nonEmpty(optionalString(attrs, AttrBrand)),
	}
	var dropped []string
	facts.clientUUID, facts.clientUUIDKind, dropped = clientIdentity(attrs)
	if event == EventDisconnect {
		ended := ev.Time
		facts.endedAt = &ended
		facts.durationMs = int32Attr(attrs, AttrDurationMs, 0)
		var rejected []string
		facts.bytesIn, rejected = bytesAttr(attrs, AttrBytesIn, ReasonInvalidBytesIn, rejected)
		facts.bytesOut, rejected = bytesAttr(attrs, AttrBytesOut, ReasonInvalidBytesOut, rejected)
		dropped = append(dropped, rejected...)
	}

	g := store.Geo{
		Country: countryValue(attrs),
		ASN:     int32Attr(attrs, AttrASN, 1),
		ASOrg:   nonEmpty(optionalString(attrs, AttrASOrg)),
	}
	var geo *store.Geo
	if g.Country != nil || g.ASN != nil || g.ASOrg != nil {
		geo = &g
	}

	return parsedLine{
		event:   ev,
		stage:   stageOf(event, secret, intent),
		session: facts,
		geo:     geo,
		dropped: dropped,
	}, ""
}

// clientIdentity reads the client UUID and its kind of a line. Both are set only when the UUID is a
// valid UUID, and the UUID is returned in lower case. A value that does not meet the rules is
// dropped and its reason is returned. An invalid UUID drops its kind too, but counts once. A kind
// without a UUID on the same line is dropped and counted.
func clientIdentity(attrs map[string]any) (uuid, kind *string, dropped []string) {
	raw, hasUUID := attrs[AttrClientUUID]
	_, hasKind := attrs[AttrClientUUIDKind]
	if !hasUUID {
		if hasKind {
			return nil, nil, []string{ReasonInvalidClientUUIDKind}
		}
		return nil, nil, nil
	}

	s, _ := raw.(string) // a JSON number or any other type is not a UUID
	valid, ok := normalizeUUID(s)
	if !ok {
		return nil, nil, []string{ReasonInvalidClientUUID}
	}
	uuid = &valid
	if hasKind {
		if k, isString := attrs[AttrClientUUIDKind].(string); isString && (k == ClientUUIDKindOffline || k == ClientUUIDKindOther) {
			kind = &k
		} else {
			dropped = append(dropped, ReasonInvalidClientUUIDKind)
		}
	}
	return uuid, kind, dropped
}

// normalizeUUID returns s in lower case when it has the 8-4-4-4-12 hexadecimal form, in either case.
func normalizeUUID(s string) (string, bool) {
	if len(s) != 36 {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return "", false
			}
		default:
			if !isHexDigit(c) {
				return "", false
			}
		}
	}
	return strings.ToLower(s), true
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// knownEvent reports whether the event name is one of the Lanius event names.
func knownEvent(name string) bool {
	switch name {
	case EventHandshake, EventLogin, EventClientBrand, EventChat, EventCommand, EventPayload, EventDisconnect:
		return true
	}
	return false
}

// stageOf maps an event to the stage it moves its session to. A status handshake and every other
// handshake give at least ping; a login handshake and a login-type command give login.
func stageOf(event string, secret bool, intent *string) store.Stage {
	switch event {
	case EventHandshake:
		if intent != nil && *intent == intentLogin {
			return store.StageLogin
		}
		return store.StagePing
	case EventLogin:
		return store.StageLogin
	case EventCommand:
		if secret {
			return store.StageLogin
		}
		return store.StageChatOrCommand
	case EventChat:
		return store.StageChatOrCommand
	case EventPayload:
		return store.StagePayload
	default: // client_brand and disconnect do not move the stage
		return store.StageNone
	}
}

// commandValue returns the command name as it is stored, and whether the name is a password
// command. For a password command only the bare name is kept, so that no password can reach the
// command column either.
func commandValue(attrs map[string]any) (*string, bool) {
	raw := optionalString(attrs, AttrCommand)
	if raw == nil {
		return nil, false
	}
	head := strings.ToLower(strings.TrimPrefix(firstField(*raw), "/"))
	if PasswordCommands[head] {
		return &head, true
	}
	return raw, false
}

// dedupKey is the sha256 over the nanosecond timestamp, the session identifier, the event name and
// the attributes in canonical JSON (keys sorted, numbers kept as written). Separator bytes keep the
// fields apart; JSON cannot contain a raw NUL byte, so the last field needs none.
func dedupKey(ts time.Time, sessionID, event string, attrs map[string]any) ([]byte, error) {
	canonical, err := json.Marshal(attrs)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	h.Write([]byte(strconv.FormatInt(ts.UnixNano(), 10)))
	h.Write([]byte{0})
	h.Write([]byte(sessionID))
	h.Write([]byte{0})
	h.Write([]byte(event))
	h.Write([]byte{0})
	h.Write(canonical)
	return h.Sum(nil), nil
}

// isCanonicalUUID reports whether s is a lowercase UUID in the 8-4-4-4-12 form.
func isCanonicalUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return true
}

// addressValue parses the client address. An absent attribute gives the zero address, which the
// disconnect lines of Lanius carry; the ingester then takes the address of the session. A present
// value must be a string that parses. A zone makes it invalid; an IPv4-mapped IPv6 address is stored
// in its IPv4 form.
func addressValue(attrs map[string]any) (netip.Addr, bool) {
	raw, present := attrs[AttrAddress]
	if !present {
		return netip.Addr{}, true
	}
	s, ok := raw.(string)
	if !ok {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || addr.Zone() != "" {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// cgnat is the shared address space of carrier-grade NAT, RFC 6598.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// publicAddress reports whether the address is a public unicast address. The honeypot is reached
// from the internet through NAT that keeps the source address, so a loopback, private, link-local,
// CGNAT, unspecified or multicast source is internal traffic. Documentation ranges are not listed
// here and count as public.
func publicAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsUnspecified() || addr.IsMulticast() || cgnat.Contains(addr) {
		return false
	}
	return addr.IsGlobalUnicast()
}

// countryValue returns the two-letter country code in upper case, or nil.
func countryValue(attrs map[string]any) *string {
	raw, ok := stringValue(attrs, AttrCountry)
	if !ok {
		return nil
	}
	c := strings.ToUpper(raw)
	if len(c) != 2 || !isASCIILetter(c[0]) || !isASCIILetter(c[1]) {
		return nil
	}
	return &c
}

func isASCIILetter(c byte) bool {
	return c >= 'A' && c <= 'Z'
}

// bytesAttr reads one byte count of a disconnect record. An absent value is nil with no reason. A
// value that is negative, not an integer or above 2^63-1 is nil and its reason is appended to
// rejected; the line itself is still stored.
func bytesAttr(attrs map[string]any, key, reason string, rejected []string) (*int64, []string) {
	if _, present := attrs[key]; !present {
		return nil, rejected
	}
	n, ok := integerValue(attrs, key)
	if !ok || n < 0 {
		return nil, append(rejected, reason)
	}
	return &n, rejected
}

// int32Attr reads an integer attribute and keeps it when it is at least lowest and fits int32.
func int32Attr(attrs map[string]any, key string, lowest int64) *int32 {
	n, ok := integerValue(attrs, key)
	if !ok || n < lowest || n > math.MaxInt32 {
		return nil
	}
	v := int32(n)
	return &v
}

// integerValue reads an integer sent as a JSON number or as a numeric string.
func integerValue(attrs map[string]any, key string) (int64, bool) {
	switch v := attrs[key].(type) {
	case json.Number:
		n, err := strconv.ParseInt(v.String(), 10, 64)
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n, err == nil
	}
	return 0, false
}

// stringValue returns the attribute when it is a JSON string.
func stringValue(attrs map[string]any, key string) (string, bool) {
	s, ok := attrs[key].(string)
	return s, ok
}

// optionalString returns the string attribute with NUL bytes removed, or nil when it is absent.
func optionalString(attrs map[string]any, key string) *string {
	raw, ok := stringValue(attrs, key)
	if !ok {
		return nil
	}
	s := cleanString(raw)
	return &s
}

// scalarString accepts a string or a JSON number, and returns its text.
func scalarString(attrs map[string]any, key string) *string {
	switch v := attrs[key].(type) {
	case string:
		s := cleanString(v)
		return &s
	case json.Number:
		s := v.String()
		return &s
	}
	return nil
}

// nonEmpty drops a nil or empty value.
func nonEmpty(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}

// cleanString removes NUL bytes, which PostgreSQL text cannot hold.
func cleanString(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

// truncateText removes NUL bytes and keeps the first maxTextRunes characters.
func truncateText(s string) string {
	n := 0
	for i := range s {
		if n == maxTextRunes {
			return s[:i]
		}
		n++
	}
	return s
}

// firstField returns the first whitespace-separated word, or "".
func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}
