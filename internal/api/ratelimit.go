package api

import (
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// defaultOffenseLookback is the lookback of the offense count when RateLimitView leaves it zero.
const defaultOffenseLookback = 720 * time.Hour

// RateLimitView is the rate-limit configuration that the bot views apply. A zero value disables the
// rate-limit fields: they report false, null and 0 (openspec track-rate-limit-and-traffic, honeypot
// stats API spec).
type RateLimitView struct {
	// Enabled is true when the firewall integration runs.
	Enabled bool
	// Lookback is the window of the offense count. Zero means 30 days.
	Lookback time.Duration
}

// offenseWindow returns the window of the rate-limit reads at the current time of the server clock.
func (s *Server) offenseWindow() store.OffenseWindow {
	now := s.clock.Now().UTC()
	return store.OffenseWindow{Now: now, Since: now.Add(-s.rl.Lookback)}
}

// gateRateLimit clears the rate-limit state of a bot when the feature is disabled, so that the views
// report the disabled values whatever the store holds.
func gateRateLimit(enabled bool, b *store.BotRow) {
	if !enabled {
		b.ActiveBan = nil
		b.Offenses = 0
	}
}

// windowOf returns the offense window of the clock, for the stream loader.
func windowOf(clockNow time.Time, lookback time.Duration) store.OffenseWindow {
	now := clockNow.UTC()
	return store.OffenseWindow{Now: now, Since: now.Add(-lookback)}
}
