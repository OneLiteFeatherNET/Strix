package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// The operator commands `strix ban` and `strix unban` (openspec track-rate-limit-and-traffic, design
// decision 6). Each changes the firewall first and the database second, so that the database never
// says banned while the firewall does not enforce it.
const (
	banCommand   = "ban"
	unbanCommand = "unban"
	durationFlag = "--duration"
)

// Firewall is the alias utility part that the ban commands need. The OPNsense client satisfies it.
type Firewall interface {
	AddAddress(ctx context.Context, address string) error
	RemoveAddress(ctx context.Context, address string) error
}

// BanDeps are the collaborators of the ban commands.
type BanDeps struct {
	Ledger   store.OffenseLedger
	Firewall Firewall
	Policy   store.BanPolicy
	Clock    clock.Clock
}

// Fixed errors of the ban commands. They never carry an argument, an address or a store or firewall
// error text.
var (
	errBanUsage       = errors.New("usage: strix ban <ip> --duration <d> | strix unban <ip>")
	errBanAddress     = errors.New("the address must be a canonical IP address")
	errBanDuration    = errors.New("--duration must be a positive duration such as 24h")
	errBanRefused     = errors.New("the firewall did not accept the change; the database was not changed")
	errBanLedgerRead  = errors.New("the offenses could not be read")
	errBanLedgerWrite = errors.New("the offense could not be recorded; the firewall may already have changed")
)

// banCommandLine is a parsed `strix ban` or `strix unban` command.
type banCommandLine struct {
	action   string
	addr     netip.Addr
	duration time.Duration
}

// ParseBanArgs reads the arguments of the ban commands. The first argument is ban or unban, followed by
// one canonical IP address. ban also takes --duration as "--duration value" or "--duration=value", a
// positive Go duration. Nothing else is accepted.
func ParseBanArgs(args []string) (banCommandLine, error) {
	if len(args) < 2 {
		return banCommandLine{}, errBanUsage
	}
	cmd := banCommandLine{action: args[0]}
	if cmd.action != banCommand && cmd.action != unbanCommand {
		return banCommandLine{}, errBanUsage
	}
	addr, err := netip.ParseAddr(args[1])
	if err != nil || addr.String() != args[1] || addr.Zone() != "" {
		return banCommandLine{}, errBanAddress
	}
	cmd.addr = addr

	rest := args[2:]
	if cmd.action == unbanCommand {
		if len(rest) != 0 {
			return banCommandLine{}, errBanUsage
		}
		return cmd, nil
	}
	var raw string
	var have bool
	for i := 0; i < len(rest); i++ {
		switch {
		case rest[i] == durationFlag && i+1 < len(rest):
			raw, have = rest[i+1], true
			i++
		case strings.HasPrefix(rest[i], durationFlag+"="):
			raw, have = strings.TrimPrefix(rest[i], durationFlag+"="), true
		default:
			return banCommandLine{}, errBanUsage
		}
	}
	if !have {
		return banCommandLine{}, errBanDuration
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return banCommandLine{}, errBanDuration
	}
	cmd.duration = d
	return cmd, nil
}

// RunBan runs one ban command. A ban is added to the firewall and then recorded with the fixed length;
// an unban is removed from the firewall and then released. The output carries counts and times only.
func RunBan(ctx context.Context, d BanDeps, args []string, out io.Writer) error {
	cmd, err := ParseBanArgs(args)
	if err != nil {
		return err
	}
	now := d.Clock.Now().UTC()
	addr := cmd.addr.String()

	if cmd.action == banCommand {
		if err := d.Firewall.AddAddress(ctx, addr); err != nil {
			return errBanRefused
		}
		created, err := d.Ledger.ApplyOffenses(ctx, store.OffenseChanges{
			Policy: d.Policy,
			Opens:  []store.NewOffense{{IP: cmd.addr, DetectedAt: now, Fixed: cmd.duration}},
		})
		if err != nil || len(created) != 1 {
			return errBanLedgerWrite
		}
		_, err = fmt.Fprintf(out, "banned: offense=%d until=%s\n", created[0].OffenseNumber,
			created[0].BanUntil.Format(time.RFC3339))
		return err
	}

	open, err := d.Ledger.OpenOffenses(ctx)
	if err != nil {
		return errBanLedgerRead
	}
	if err := d.Firewall.RemoveAddress(ctx, addr); err != nil {
		return errBanRefused
	}
	var releases []store.OffenseRelease
	for _, o := range open {
		if o.IP == cmd.addr {
			releases = append(releases, store.OffenseRelease{IP: cmd.addr, At: now, By: store.ReleasedByManual})
		}
	}
	if len(releases) > 0 {
		if _, err := d.Ledger.ApplyOffenses(ctx, store.OffenseChanges{Releases: releases}); err != nil {
			return errBanLedgerWrite
		}
	}
	_, err = fmt.Fprintln(out, "unbanned")
	return err
}
