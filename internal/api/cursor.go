package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/netip"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// cursorFields is the JSON object inside a bot-list cursor: the sort key ("s"), the time of the
// last item for the time sorts ("t", RFC 3339 with nanoseconds), the session count for the sessions
// sort ("n") and the address ("ip"). Pointers tell a missing field from a zero value.
type cursorFields struct {
	S  *string `json:"s"`
	T  *string `json:"t,omitempty"`
	N  *int    `json:"n,omitempty"`
	IP *string `json:"ip"`
}

// errBadCursor is the error for a cursor that is malformed or belongs to another sort.
var errBadCursor = paramError("cursor")

// encodeCursor returns the opaque cursor of the keyset k under sort: base64url without padding of
// the JSON object of cursorFields.
func encodeCursor(sort store.SortKey, k store.Keyset) string {
	name := string(sort)
	ip := k.IP.String()
	f := cursorFields{S: &name, IP: &ip}
	if sort == store.SortSessions {
		n := k.Count
		f.N = &n
	} else {
		t := k.Time.UTC().Format(time.RFC3339Nano)
		f.T = &t
	}
	// The struct holds only strings, ints and pointers, so marshalling cannot fail.
	raw, _ := json.Marshal(f)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeCursor validates a cursor for the bot list sorted by sort and returns its keyset. Every
// field is checked: the sort must be the request's sort, the address must parse without a zone, the
// time must parse for the time sorts, the count must be an integer for the sessions sort, and no
// other field may appear.
func decodeCursor(value string, sort store.SortKey) (store.Keyset, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return store.Keyset{}, errBadCursor
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f cursorFields
	if err := dec.Decode(&f); err != nil {
		return store.Keyset{}, errBadCursor
	}
	if _, err := dec.Token(); err != io.EOF {
		return store.Keyset{}, errBadCursor
	}

	if f.S == nil || store.SortKey(*f.S) != sort || f.IP == nil {
		return store.Keyset{}, errBadCursor
	}
	ip, err := netip.ParseAddr(*f.IP)
	if err != nil || ip.Zone() != "" {
		return store.Keyset{}, errBadCursor
	}
	k := store.Keyset{IP: ip}

	if sort == store.SortSessions {
		if f.N == nil || f.T != nil {
			return store.Keyset{}, errBadCursor
		}
		k.Count = *f.N
		return k, nil
	}
	if f.T == nil || f.N != nil {
		return store.Keyset{}, errBadCursor
	}
	t, err := time.Parse(time.RFC3339Nano, *f.T)
	if err != nil {
		return store.Keyset{}, errBadCursor
	}
	k.Time = t
	return k, nil
}
