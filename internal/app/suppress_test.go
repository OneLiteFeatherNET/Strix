package app

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// suppressSecret is text that must never reach the output or an error message of the operator command.
const suppressSecret = "operator-secret-reason-7f3a"

// dsnSecret stands for a password inside the database URL.
const dsnSecret = "hunter2-dsn-password"

// parseOK parses args and fails the test when the parser rejects them.
func parseOK(t *testing.T, args ...string) (netip.Addr, string) {
	t.Helper()
	addr, reason, err := ParseSuppressArgs(args)
	if err != nil {
		t.Fatalf("ParseSuppressArgs(%q) error = %v, want none", args, err)
	}
	return addr, reason
}

// parseRejected parses args and fails the test when the parser accepts them.
func parseRejected(t *testing.T, args ...string) error {
	t.Helper()
	_, _, err := ParseSuppressArgs(args)
	if err == nil {
		t.Fatalf("ParseSuppressArgs(%q) error = nil, want a rejection", args)
	}
	return err
}

func TestParseSuppressArgsAcceptsAddressThenReason(t *testing.T) {
	addr, reason := parseOK(t, "203.0.113.7", "--reason", "scanner abuse")

	if addr != netip.MustParseAddr("203.0.113.7") || reason != "scanner abuse" {
		t.Errorf("parsed (%v, %q), want (203.0.113.7, scanner abuse)", addr, reason)
	}
}

func TestParseSuppressArgsAcceptsReasonBeforeAddress(t *testing.T) {
	addr, reason := parseOK(t, "--reason", "data request", "2001:db8::1")

	if addr != netip.MustParseAddr("2001:db8::1") || reason != "data request" {
		t.Errorf("parsed (%v, %q), want (2001:db8::1, data request)", addr, reason)
	}
}

func TestParseSuppressArgsAcceptsEqualsForm(t *testing.T) {
	addr, reason := parseOK(t, "--reason=data request", "203.0.113.7")

	if addr != netip.MustParseAddr("203.0.113.7") || reason != "data request" {
		t.Errorf("parsed (%v, %q), want (203.0.113.7, data request)", addr, reason)
	}
}

func TestParseSuppressArgsRejectsNonCanonicalIPv6WithUppercaseHex(t *testing.T) {
	parseRejected(t, "2001:DB8::1", "--reason", "x")
}

func TestParseSuppressArgsRejectsZone(t *testing.T) {
	parseRejected(t, "fe80::1%eth0", "--reason", "x")
}

func TestParseSuppressArgsRejectsInvalidAddress(t *testing.T) {
	parseRejected(t, "203.0.113", "--reason", "x")
}

func TestParseSuppressArgsRejectsMissingReason(t *testing.T) {
	parseRejected(t, "203.0.113.7")
}

func TestParseSuppressArgsRejectsReasonFlagWithoutValue(t *testing.T) {
	parseRejected(t, "203.0.113.7", "--reason")
}

func TestParseSuppressArgsRejectsEmptyReason(t *testing.T) {
	parseRejected(t, "203.0.113.7", "--reason", "")
	parseRejected(t, "203.0.113.7", "--reason=")
}

func TestParseSuppressArgsRejectsWhitespaceReason(t *testing.T) {
	parseRejected(t, "203.0.113.7", "--reason", " \t  ")
}

func TestParseSuppressArgsRejectsReasonOf201Runes(t *testing.T) {
	parseRejected(t, "203.0.113.7", "--reason", strings.Repeat("a", 201))
}

func TestParseSuppressArgsAccepts200MultibyteRunes(t *testing.T) {
	// 200 runes of two bytes each: 400 bytes, but within the 200-character limit.
	reason := strings.Repeat("ä", 200)

	_, got := parseOK(t, "203.0.113.7", "--reason", reason)

	if got != reason {
		t.Errorf("reason length = %d runes, want the 200-rune reason unchanged", len([]rune(got)))
	}
}

func TestParseSuppressArgsRejectsReasonWithNULByte(t *testing.T) {
	parseRejected(t, "203.0.113.7", "--reason", "scanner\x00abuse")
}

func TestParseSuppressArgsRejectsTwoAddresses(t *testing.T) {
	parseRejected(t, "203.0.113.7", "198.51.100.1", "--reason", "x")
}

func TestParseSuppressArgsRejectsUnknownFlag(t *testing.T) {
	parseRejected(t, "203.0.113.7", "--force", "--reason", "x")
}

func TestParseSuppressArgsRejectsRepeatedReason(t *testing.T) {
	parseRejected(t, "203.0.113.7", "--reason", "x", "--reason", "y")
}

func TestParseSuppressArgsRejectsMissingAddress(t *testing.T) {
	parseRejected(t, "--reason", "x")
}

func TestParseSuppressArgsErrorsNeverEchoAddressOrReason(t *testing.T) {
	cases := map[string][]string{
		"bad address":       {"203.0.113.7x", "--reason", suppressSecret},
		"unknown flag":      {"203.0.113.7", "--" + suppressSecret + "=1", "--reason", suppressSecret},
		"empty reason":      {"203.0.113.7", "--reason", "  "},
		"second positional": {"203.0.113.7", suppressSecret, "--reason", "x"},
		"long reason":       {"203.0.113.7", "--reason", suppressSecret + strings.Repeat("a", 200)},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			err := parseRejected(t, args...)

			for _, forbidden := range []string{suppressSecret, "203.0.113"} {
				if strings.Contains(err.Error(), forbidden) {
					t.Errorf("error %q echoes %q", err.Error(), forbidden)
				}
			}
		})
	}
}

// fakeSuppressor records the calls of RunSuppress and answers with res and err.
type fakeSuppressor struct {
	calls int
	res   store.SuppressResult
	err   error
}

// Suppress implements Suppressor.
func (f *fakeSuppressor) Suppress(_ context.Context, _ netip.Addr, _ string) (store.SuppressResult, error) {
	f.calls++
	return f.res, f.err
}

// openWith returns an OpenFunc that hands out st and counts the calls to it.
func openWith(st Suppressor, opened *int) OpenFunc {
	return func(context.Context, string) (Suppressor, func(), error) {
		*opened++
		return st, func() {}, nil
	}
}

func TestRunSuppressRejectsInvalidArgumentsWithoutOpeningStore(t *testing.T) {
	opened := 0
	var out bytes.Buffer

	err := RunSuppress(context.Background(), "postgres://u@h/db", []string{"203.0.113.7"}, &out, openWith(&fakeSuppressor{}, &opened))

	if err == nil {
		t.Fatal("RunSuppress error = nil, want a rejection of the missing reason")
	}
	if opened != 0 {
		t.Errorf("store opened %d times for invalid arguments, want 0", opened)
	}
	if out.Len() != 0 {
		t.Errorf("output for invalid arguments = %q, want none", out.String())
	}
}

func TestRunSuppressPrintsCountsOnlyAfterSuppressing(t *testing.T) {
	fake := &fakeSuppressor{res: store.SuppressResult{Events: 3, Sessions: 1, Bots: 1}}
	opened := 0
	var out bytes.Buffer

	err := RunSuppress(context.Background(), "postgres://u@h/db", []string{"203.0.113.7", "--reason", suppressSecret}, &out, openWith(fake, &opened))

	if err != nil {
		t.Fatalf("RunSuppress error = %v, want none", err)
	}
	if got, want := out.String(), "suppressed: events=3 sessions=1 bots=1\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestRunSuppressOutputNeverContainsReasonAddressOrDatabaseURL(t *testing.T) {
	fake := &fakeSuppressor{res: store.SuppressResult{Events: 1}}
	opened := 0
	var out bytes.Buffer
	dsn := "postgres://strix:" + dsnSecret + "@db.internal/strix"

	if err := RunSuppress(context.Background(), dsn, []string{"203.0.113.7", "--reason", suppressSecret}, &out, openWith(fake, &opened)); err != nil {
		t.Fatalf("RunSuppress error = %v, want none", err)
	}

	for _, forbidden := range []string{suppressSecret, "203.0.113.7", dsnSecret} {
		if strings.Contains(out.String(), forbidden) {
			t.Errorf("output %q contains %q", out.String(), forbidden)
		}
	}
}

func TestRunSuppressRunTwiceReportsAlreadySuppressedTheSecondTime(t *testing.T) {
	mem := storetest.NewMemory()
	seedBotOf(t, mem, "203.0.113.7")
	opened := 0
	open := openWith(mem, &opened)
	var first, second bytes.Buffer
	args := []string{"203.0.113.7", "--reason", suppressSecret}

	if err := RunSuppress(context.Background(), "postgres://u@h/db", args, &first, open); err != nil {
		t.Fatalf("first RunSuppress error = %v, want none", err)
	}
	if err := RunSuppress(context.Background(), "postgres://u@h/db", args, &second, open); err != nil {
		t.Fatalf("second RunSuppress error = %v, want none", err)
	}

	if got, want := first.String(), "suppressed: events=1 sessions=1 bots=1\n"; got != want {
		t.Errorf("first output = %q, want %q", got, want)
	}
	if got, want := second.String(), "already suppressed: nothing changed\n"; got != want {
		t.Errorf("second output = %q, want %q", got, want)
	}
}

func TestRunSuppressOpenFailureDoesNotEchoDatabaseURL(t *testing.T) {
	open := func(context.Context, string) (Suppressor, func(), error) {
		return nil, nil, errors.New("dial postgres://strix:" + dsnSecret + "@db.internal: refused")
	}
	var out bytes.Buffer

	err := RunSuppress(context.Background(), "postgres://strix:"+dsnSecret+"@db.internal/strix", []string{"203.0.113.7", "--reason", "x"}, &out, open)

	if err == nil {
		t.Fatal("RunSuppress error = nil, want the open failure")
	}
	if strings.Contains(err.Error(), dsnSecret) {
		t.Errorf("error %q echoes the database password", err.Error())
	}
}

func TestRunSuppressStoreFailureDoesNotEchoErrorText(t *testing.T) {
	fake := &fakeSuppressor{err: errors.New("ERROR: " + suppressSecret + " " + dsnSecret)}
	opened := 0
	var out bytes.Buffer

	err := RunSuppress(context.Background(), "postgres://u@h/db", []string{"203.0.113.7", "--reason", "x"}, &out, openWith(fake, &opened))

	if err == nil {
		t.Fatal("RunSuppress error = nil, want the store failure")
	}
	if strings.Contains(err.Error(), dsnSecret) || strings.Contains(err.Error(), suppressSecret) {
		t.Errorf("error %q echoes the store error text", err.Error())
	}
	if out.Len() != 0 {
		t.Errorf("output after a store failure = %q, want none", out.String())
	}
}

// seedBotOf stores one session with one event from ip, so that suppressing ip removes one event,
// one session and one bot row.
func seedBotOf(t *testing.T, st store.Store, ip string) {
	t.Helper()
	addr := netip.MustParseAddr(ip)
	at := time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)
	const sid = "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182"
	_, err := st.WriteBatch(context.Background(), store.Batch{
		Sessions: []store.SessionUpdate{{SessionID: sid, IP: addr, StartedAt: at, Stage: store.StagePing}},
		Events: []store.Event{{
			DedupKey:  []byte("seed-event"),
			SessionID: sid,
			IP:        addr,
			Time:      at,
			Kind:      "handshake",
		}},
	})
	if err != nil {
		t.Fatalf("seed WriteBatch error = %v", err)
	}
}
