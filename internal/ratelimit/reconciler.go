// Package ratelimit keeps the rate-limit state of the honeypot in step with the firewall. Each cycle
// reads the table of the firewall alias, records new offenses, removes expired bans from the table and
// re-adds active bans that a filter reload has cleared (openspec track-rate-limit-and-traffic, design
// decision 4). The database decides what is active; the firewall only enforces it.
package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/opnsense"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// Firewall is the alias utility of the firewall. The OPNsense client satisfies it.
type Firewall interface {
	ListAlias(ctx context.Context) (opnsense.Listing, error)
	AddAddress(ctx context.Context, address string) error
	RemoveAddress(ctx context.Context, address string) error
}

// Leader is the ingestion lock. Only the replica that holds it runs a cycle. postgres.Leader satisfies it.
type Leader interface {
	Acquire(ctx context.Context) (bool, error)
}

// errPollFailed reports that the table could not be read. A failed poll changes nothing.
var errPollFailed = errors.New("rate-limit poll failed")

// Reconciler runs the rate-limit cycle. Its fields are required except Logger and Metrics.
type Reconciler struct {
	Firewall Firewall
	Ledger   store.OffenseLedger
	Leader   Leader
	Policy   store.BanPolicy
	Clock    clock.Clock
	Logger   *slog.Logger
	Metrics  *Metrics
}

func (r *Reconciler) log() *slog.Logger {
	if r.Logger == nil {
		return slog.Default()
	}
	return r.Logger
}

// Run runs one cycle per interval on the reconciler's clock until ctx is done. The first cycle runs
// one interval after the start. A failed cycle is logged and the next one runs on time.
func (r *Reconciler) Run(ctx context.Context, interval time.Duration) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.Clock.After(interval):
		}
		if err := r.Cycle(ctx); err != nil {
			r.log().Warn("rate-limit cycle failed", "error", err.Error())
		}
	}
}

// Cycle runs one reconciliation. It returns an error when the poll or the database write failed; a
// failed firewall call of a removal or a re-add is counted and logged, not returned.
func (r *Reconciler) Cycle(ctx context.Context) error {
	held, err := r.Leader.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire ingestion lock: %w", err)
	}
	if !held {
		return nil
	}

	polled := r.Clock.Now().UTC()
	listing, err := r.Firewall.ListAlias(ctx)
	if err != nil {
		r.Metrics.poll(false)
		r.log().Warn("rate-limit poll failed", "error", err.Error())
		return errPollFailed
	}
	r.Metrics.poll(true)
	r.Metrics.setLastSuccess(polled)
	if listing.Skipped > 0 {
		r.log().Info("rate-limit table entries skipped", "entries", listing.Skipped)
	}

	listed := make(map[netip.Addr]bool, len(listing.Addresses))
	for _, a := range listing.Addresses {
		listed[a] = true
	}
	open, err := r.Ledger.OpenOffenses(ctx)
	if err != nil {
		return fmt.Errorf("read open offenses: %w", err)
	}
	hasOpen := make(map[netip.Addr]bool, len(open))
	for _, o := range open {
		hasOpen[o.IP] = true
	}

	var changes store.OffenseChanges
	changes.Policy = r.Policy
	for _, a := range listing.Addresses {
		if !hasOpen[a] {
			changes.Opens = append(changes.Opens, store.NewOffense{IP: a, DetectedAt: polled})
			hasOpen[a] = true // a duplicate entry of one address is one offense
		}
	}

	notEnforced := 0
	for _, o := range open {
		if o.BanUntil.After(polled) {
			// Active ban. A missing entry means a reload cleared the table: enforce the ban again.
			if listed[o.IP] {
				continue
			}
			if err := r.Firewall.AddAddress(ctx, o.IP.String()); err != nil {
				r.Metrics.readd(false)
				notEnforced++
				r.log().Warn("rate-limit re-add failed", "error", err.Error())
				continue
			}
			r.Metrics.readd(true)
			continue
		}
		// Expired ban. An entry that is already gone needs no call; a listed one is removed first.
		if !listed[o.IP] {
			changes.Releases = append(changes.Releases, store.OffenseRelease{IP: o.IP, At: polled, By: store.ReleasedByExpiry})
			continue
		}
		if err := r.Firewall.RemoveAddress(ctx, o.IP.String()); err != nil {
			r.Metrics.removal(false)
			r.log().Warn("rate-limit removal failed", "error", err.Error())
			continue
		}
		r.Metrics.removal(true)
		changes.Releases = append(changes.Releases, store.OffenseRelease{IP: o.IP, At: polled, By: store.ReleasedByExpiry})
	}
	r.Metrics.setNotEnforced(notEnforced)

	if len(changes.Opens) == 0 && len(changes.Releases) == 0 {
		return nil
	}
	// A replica that lost the lock during the cycle writes nothing after the loss.
	held, err = r.Leader.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire ingestion lock: %w", err)
	}
	if !held {
		return nil
	}
	created, err := r.Ledger.ApplyOffenses(ctx, changes)
	if err != nil {
		return fmt.Errorf("record offenses: %w", err)
	}
	if len(created) > 0 {
		r.log().Info("rate-limit offenses recorded", "offenses", len(created))
	}
	return nil
}
