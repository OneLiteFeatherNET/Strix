package stats

import "fmt"

// Queries holds the PromQL expressions of design.md, decision 2, for one job and one range.
type Queries struct {
	// Handshakes is totals.handshakes.
	Handshakes string
	// StatusPings is totals.statusPings.
	StatusPings string
	// LoginAttempts is totals.loginAttempts.
	LoginAttempts string
	// Commands is totals.commands.
	Commands string
	// ChatMessages is totals.chatMessages.
	ChatMessages string
	// Payloads is totals.payloads.
	Payloads string
	// SeriesStatusPings is the range query of series.points[].statusPings, evaluated per step.
	SeriesStatusPings string
	// SeriesLogins is the range query of series.points[].logins, evaluated per step.
	SeriesLogins string
	// TopCountries is the top list topCountries.
	TopCountries string
	// TopClientBrands is the top list topClientBrands.
	TopClientBrands string
	// TopCommands is the top list topCommands.
	TopCommands string
	// ProtocolVersions is the top list protocolVersions.
	ProtocolVersions string
	// PayloadKinds is the top list payloadKinds.
	PayloadKinds string
	// SimPeak is simulation.playersPeak, and the presence of the simulation of the range.
	SimPeak string
	// SimPlayersNow is simulation.playersNow.
	SimPlayersNow string
	// SimSeries is the range query of simulation.points[].players, evaluated per step.
	SimSeries string
	// SimInteractions is simulation.interactions, one value per kind.
	SimInteractions string
}

// BuildQueries returns the PromQL expressions for the job and the range. Totals and top lists cover
// the window of the range; the series queries cover one step. The windows are the literal range and
// step names of the contract, so that the queries read as in design.md. The job name is inserted as
// it is given.
func BuildQueries(job string, r RangeSpec) Queries {
	w := r.Name
	s := r.StepName
	return Queries{
		Handshakes:        fmt.Sprintf(`sum(increase(lanius_handshakes_total{job="%s"}[%s]))`, job, w),
		StatusPings:       fmt.Sprintf(`sum(increase(lanius_handshakes_total{job="%s",intent="status"}[%s]))`, job, w),
		LoginAttempts:     fmt.Sprintf(`sum(increase(lanius_handshakes_total{job="%s",intent="login"}[%s]))`, job, w),
		Commands:          fmt.Sprintf(`sum(increase(lanius_commands_total{job="%s"}[%s]))`, job, w),
		ChatMessages:      fmt.Sprintf(`sum(increase(lanius_chat_messages_total{job="%s"}[%s]))`, job, w),
		Payloads:          fmt.Sprintf(`sum(increase(lanius_payloads_total{job="%s"}[%s]))`, job, w),
		SeriesStatusPings: fmt.Sprintf(`sum(increase(lanius_handshakes_total{job="%s",intent="status"}[%s]))`, job, s),
		SeriesLogins:      fmt.Sprintf(`sum(increase(lanius_logins_total{job="%s"}[%s]))`, job, s),
		TopCountries:      fmt.Sprintf(`topk(10, sum by (country) (increase(lanius_handshakes_total{job="%s",country!="unknown"}[%s])))`, job, w),
		TopClientBrands:   fmt.Sprintf(`topk(10, sum by (brand) (increase(lanius_client_brands_total{job="%s"}[%s])))`, job, w),
		TopCommands:       fmt.Sprintf(`topk(10, sum by (command) (increase(lanius_commands_total{job="%s"}[%s])))`, job, w),
		ProtocolVersions:  fmt.Sprintf(`topk(10, sum by (protocol_version) (increase(lanius_handshakes_total{job="%s"}[%s])))`, job, w),
		PayloadKinds:      fmt.Sprintf(`topk(10, sum by (kind) (increase(lanius_payloads_total{job="%s"}[%s])))`, job, w),
		SimPeak:           fmt.Sprintf(`max(max_over_time(lanius_simulated_players{job="%s"}[%s]))`, job, w),
		SimPlayersNow:     fmt.Sprintf(`max(last_over_time(lanius_simulated_players{job="%s"}[%s]))`, job, simNowWindow),
		SimSeries:         fmt.Sprintf(`max(max_over_time(lanius_simulated_players{job="%s"}[%s]))`, job, s),
		SimInteractions:   fmt.Sprintf(`sum by (kind) (increase(lanius_simulation_interactions_total{job="%s"}[%s]))`, job, w),
	}
}

// simNowWindow is the window of simulation.playersNow: the newest sample of the last five minutes.
const simNowWindow = "5m"

// peakQuery is the PromQL instant query of the peak bit rate over the range name (openspec
// track-rate-limit-and-traffic, design decision 10). It sums both directions of the Lanius byte counter.
func peakQuery(rangeName string) string {
	return "max_over_time(sum(rate(lanius_bytes_total[5m]))[" + rangeName + ":5m]) * 8"
}
