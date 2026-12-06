package app

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// banNow is the injected time of the ban commands.
var banNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

// fakeFirewall records the calls of a ban command and answers them with its errors.
type fakeFirewall struct {
	adds, removes []string
	addErr        error
	removeErr     error
}

func (f *fakeFirewall) AddAddress(_ context.Context, addr string) error {
	f.adds = append(f.adds, addr)
	return f.addErr
}

func (f *fakeFirewall) RemoveAddress(_ context.Context, addr string) error {
	f.removes = append(f.removes, addr)
	return f.removeErr
}

// banDeps returns the collaborators of one command: an in-memory ledger, the fake firewall and a fake
// clock at banNow.
func banDeps(fw *fakeFirewall) (BanDeps, *storetest.Memory) {
	mem := storetest.NewMemory()
	return BanDeps{
		Ledger:   mem,
		Firewall: fw,
		Policy:   store.BanPolicy{Durations: []time.Duration{time.Hour, 6 * time.Hour}, Lookback: 720 * time.Hour},
		Clock:    clock.NewFake(banNow),
	}, mem
}

// openOffenseOf records an open offense of ip detected at banNow.
func openOffenseOf(t *testing.T, mem *storetest.Memory, ip string) {
	t.Helper()
	if _, err := mem.ApplyOffenses(context.Background(), store.OffenseChanges{
		Policy: store.BanPolicy{Durations: []time.Duration{time.Hour}, Lookback: 720 * time.Hour},
		Opens:  []store.NewOffense{{IP: netip.MustParseAddr(ip), DetectedAt: banNow}},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBanAddsTheAddressAndRecordsOffenseWithTheFixedLength(t *testing.T) {
	fw := &fakeFirewall{}
	d, mem := banDeps(fw)
	var out bytes.Buffer

	if err := RunBan(context.Background(), d, []string{"ban", "198.51.100.9", "--duration", "24h"}, &out); err != nil {
		t.Fatalf("RunBan: %v", err)
	}
	if len(fw.adds) != 1 || fw.adds[0] != "198.51.100.9" {
		t.Errorf("add calls = %v, want one for 198.51.100.9", fw.adds)
	}
	open, _ := mem.OpenOffenses(context.Background())
	if len(open) != 1 || !open[0].BanUntil.Equal(banNow.Add(24*time.Hour)) {
		t.Errorf("open offenses = %+v, want one that ends 24h after now", open)
	}
	if open[0].ReleasedBy != nil {
		t.Errorf("a new manual ban is released by %v, want none", *open[0].ReleasedBy)
	}
}

func TestBanWithRefusedAddWritesNoRowAndFails(t *testing.T) {
	fw := &fakeFirewall{addErr: errors.New("refused")}
	d, mem := banDeps(fw)

	err := RunBan(context.Background(), d, []string{"ban", "198.51.100.9", "--duration", "24h"}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("RunBan succeeded although the firewall refused the add")
	}
	if open, _ := mem.OpenOffenses(context.Background()); len(open) != 0 {
		t.Errorf("open offenses = %d, want none after a refused add", len(open))
	}
}

func TestUnbanRemovesTheEntryAndRecordsManualRelease(t *testing.T) {
	fw := &fakeFirewall{}
	d, mem := banDeps(fw)
	openOffenseOf(t, mem, "198.51.100.9")

	if err := RunBan(context.Background(), d, []string{"unban", "198.51.100.9"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("RunBan: %v", err)
	}
	if len(fw.removes) != 1 || fw.removes[0] != "198.51.100.9" {
		t.Errorf("remove calls = %v, want one for 198.51.100.9", fw.removes)
	}
	open, _ := mem.OpenOffenses(context.Background())
	if len(open) != 0 {
		t.Errorf("open offenses = %d, want none after unban", len(open))
	}
}

func TestUnbanWithRefusedRemovalKeepsTheOffenseOpen(t *testing.T) {
	fw := &fakeFirewall{removeErr: errors.New("refused")}
	d, mem := banDeps(fw)
	openOffenseOf(t, mem, "198.51.100.9")

	if err := RunBan(context.Background(), d, []string{"unban", "198.51.100.9"}, &bytes.Buffer{}); err == nil {
		t.Fatal("RunBan succeeded although the firewall refused the removal")
	}
	if open, _ := mem.OpenOffenses(context.Background()); len(open) != 1 {
		t.Errorf("open offenses = %d, want the offense kept open", len(open))
	}
}

func TestUnbanWithoutOpenOffenseStillRemovesTheEntry(t *testing.T) {
	fw := &fakeFirewall{}
	d, _ := banDeps(fw)

	if err := RunBan(context.Background(), d, []string{"unban", "198.51.100.9"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("RunBan: %v", err)
	}
	if len(fw.removes) != 1 {
		t.Errorf("remove calls = %v, want one", fw.removes)
	}
}

func TestInvalidAddressesAreRejectedWithoutAnyRequest(t *testing.T) {
	for _, args := range [][]string{
		{"unban", "203.0.113.0/24"},
		{"unban", "example.com"},
		{"unban", "203.0.113.007"},
		{"unban", "2001:DB8::1"},
		{"ban", "not-an-ip", "--duration", "1h"},
		{"unban"},
	} {
		fw := &fakeFirewall{}
		d, _ := banDeps(fw)
		if err := RunBan(context.Background(), d, args, &bytes.Buffer{}); err == nil {
			t.Errorf("RunBan(%v) succeeded, want an error", args)
		}
		if len(fw.adds)+len(fw.removes) != 0 {
			t.Errorf("RunBan(%v) made firewall calls %v %v", args, fw.adds, fw.removes)
		}
	}
}

func TestBanRequiresAPositiveDuration(t *testing.T) {
	for _, args := range [][]string{
		{"ban", "198.51.100.9"},
		{"ban", "198.51.100.9", "--duration", "0s"},
		{"ban", "198.51.100.9", "--duration", "soon"},
		{"ban", "198.51.100.9", "--duration", "-1h"},
	} {
		fw := &fakeFirewall{}
		d, _ := banDeps(fw)
		if err := RunBan(context.Background(), d, args, &bytes.Buffer{}); err == nil {
			t.Errorf("RunBan(%v) succeeded, want an error", args)
		}
		if len(fw.adds) != 0 {
			t.Errorf("RunBan(%v) sent an add", args)
		}
	}
}
