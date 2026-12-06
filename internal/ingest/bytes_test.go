package ingest

import (
	"math"
	"net/netip"
	"strconv"
	"testing"
	"time"
)

// disconnectWithBytes returns a disconnect record of the test session with the given byte attributes.
func disconnectWithBytes(in, out any) map[string]any {
	return map[string]any{
		AttrAddress:  nil, // a disconnect record carries no address
		AttrBytesIn:  in,
		AttrBytesOut: out,
	}
}

// bytesOf reads the bytes that a parsed line carries in its session facts.
func bytesOf(p parsedLine) (in, out *int64) {
	return p.session.bytesIn, p.session.bytesOut
}

func TestDisconnectStoresBytesGivenAsJSONNumbers(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventDisconnect, disconnectWithBytes(1200, 5400)))

	in, out := bytesOf(p)
	if in == nil || *in != 1200 || out == nil || *out != 5400 {
		t.Errorf("bytes = %v / %v, want 1200 / 5400", in, out)
	}
}

func TestDisconnectStoresBytesGivenAsNumericStrings(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventDisconnect, disconnectWithBytes("1200", "5400")))

	in, out := bytesOf(p)
	if in == nil || *in != 1200 || out == nil || *out != 5400 {
		t.Errorf("bytes = %v / %v, want 1200 / 5400 from numeric strings", in, out)
	}
}

func TestDisconnectWithoutBytesKeepsNilAndIsAccepted(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventDisconnect, disconnectWithBytes(nil, nil)))

	in, out := bytesOf(p)
	if in != nil || out != nil {
		t.Errorf("bytes = %v / %v, want nil / nil", in, out)
	}
	if p.event.Kind != EventDisconnect {
		t.Errorf("kind = %q, want disconnect", p.event.Kind)
	}
}

func TestInvalidBytesAreDroppedAndCountedWithoutDroppingTheLine(t *testing.T) {
	cases := []struct {
		name    string
		in, out any
		reasons []string
	}{
		{"negative in", -5, 100, []string{ReasonInvalidBytesIn}},
		{"non number out", 100, "many", []string{ReasonInvalidBytesOut}},
		{"above int64", 100, strconv.FormatUint(math.MaxInt64, 10) + "0", []string{ReasonInvalidBytesOut}},
		{"both invalid", "x", -1, []string{ReasonInvalidBytesIn, ReasonInvalidBytesOut}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := mustParse(t, lanius(parseTime, EventDisconnect, disconnectWithBytes(tc.in, tc.out)))

			if p.event.Kind != EventDisconnect {
				t.Fatalf("the line was not stored as a disconnect")
			}
			if len(p.dropped) != len(tc.reasons) {
				t.Fatalf("dropped = %v, want %v", p.dropped, tc.reasons)
			}
			for i, r := range tc.reasons {
				if p.dropped[i] != r {
					t.Errorf("dropped[%d] = %q, want %q", i, p.dropped[i], r)
				}
			}
		})
	}
}

func TestMaximumInt64IsAccepted(t *testing.T) {
	p := mustParse(t, lanius(parseTime, EventDisconnect, disconnectWithBytes(int64(math.MaxInt64), 0)))

	in, _ := bytesOf(p)
	if in == nil || *in != math.MaxInt64 {
		t.Errorf("bytesIn = %v, want MaxInt64", in)
	}
}

func TestNonDisconnectEventNeverCarriesBytes(t *testing.T) {
	attrs := map[string]any{AttrBytesIn: 1200, AttrBytesOut: 5400}
	p := mustParse(t, lanius(parseTime, EventChat, attrs))

	in, out := bytesOf(p)
	if in != nil || out != nil {
		t.Errorf("chat line carried bytes %v / %v into the session", in, out)
	}
}

func TestBatchCarriesBytesOfDisconnectIntoSessionUpdate(t *testing.T) {
	p := mustParse(t, lanius(parseTime.Add(time.Minute), EventDisconnect, disconnectWithBytes(10, 20)))
	b := newBatchBuilder()
	// The disconnect record has no address; the ingester takes the one of the session's other lines.
	addrs := map[string]netip.Addr{parseSession: netip.MustParseAddr("192.0.2.10")}
	if !b.add(p, addrs) {
		t.Fatal("the disconnect line was not added to the batch")
	}

	u := b.build(parseTime).Sessions[0]
	if u.BytesIn == nil || *u.BytesIn != 10 || u.BytesOut == nil || *u.BytesOut != 20 {
		t.Errorf("session update bytes = %v / %v, want 10 / 20", u.BytesIn, u.BytesOut)
	}
}
