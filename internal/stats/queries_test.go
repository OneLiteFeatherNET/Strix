package stats

import (
	"strings"
	"testing"
)

// assertQueryForEachRange checks the query of one figure for the three contract ranges. wants maps a
// range name to the exact query of design.md, decision 2.
func assertQueryForEachRange(t *testing.T, figure string, pick func(Queries) string, wants map[string]string) {
	t.Helper()
	for _, name := range []string{"24h", "7d", "30d"} {
		t.Run(name, func(t *testing.T) {
			got := pick(BuildQueries(testJob, mustRange(t, name)))
			if got != wants[name] {
				t.Errorf("%s for range %s:\n got: %s\nwant: %s", figure, name, got, wants[name])
			}
		})
	}
}

func TestTotalsHandshakesQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "totals.handshakes", func(q Queries) string { return q.Handshakes }, map[string]string{
		"24h": `sum(increase(lanius_handshakes_total{job="lanius"}[24h]))`,
		"7d":  `sum(increase(lanius_handshakes_total{job="lanius"}[7d]))`,
		"30d": `sum(increase(lanius_handshakes_total{job="lanius"}[30d]))`,
	})
}

func TestTotalsStatusPingsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "totals.statusPings", func(q Queries) string { return q.StatusPings }, map[string]string{
		"24h": `sum(increase(lanius_handshakes_total{job="lanius",intent="status"}[24h]))`,
		"7d":  `sum(increase(lanius_handshakes_total{job="lanius",intent="status"}[7d]))`,
		"30d": `sum(increase(lanius_handshakes_total{job="lanius",intent="status"}[30d]))`,
	})
}

func TestTotalsLoginAttemptsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "totals.loginAttempts", func(q Queries) string { return q.LoginAttempts }, map[string]string{
		"24h": `sum(increase(lanius_handshakes_total{job="lanius",intent="login"}[24h]))`,
		"7d":  `sum(increase(lanius_handshakes_total{job="lanius",intent="login"}[7d]))`,
		"30d": `sum(increase(lanius_handshakes_total{job="lanius",intent="login"}[30d]))`,
	})
}

func TestTotalsCommandsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "totals.commands", func(q Queries) string { return q.Commands }, map[string]string{
		"24h": `sum(increase(lanius_commands_total{job="lanius"}[24h]))`,
		"7d":  `sum(increase(lanius_commands_total{job="lanius"}[7d]))`,
		"30d": `sum(increase(lanius_commands_total{job="lanius"}[30d]))`,
	})
}

func TestTotalsChatMessagesQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "totals.chatMessages", func(q Queries) string { return q.ChatMessages }, map[string]string{
		"24h": `sum(increase(lanius_chat_messages_total{job="lanius"}[24h]))`,
		"7d":  `sum(increase(lanius_chat_messages_total{job="lanius"}[7d]))`,
		"30d": `sum(increase(lanius_chat_messages_total{job="lanius"}[30d]))`,
	})
}

func TestTotalsPayloadsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "totals.payloads", func(q Queries) string { return q.Payloads }, map[string]string{
		"24h": `sum(increase(lanius_payloads_total{job="lanius"}[24h]))`,
		"7d":  `sum(increase(lanius_payloads_total{job="lanius"}[7d]))`,
		"30d": `sum(increase(lanius_payloads_total{job="lanius"}[30d]))`,
	})
}

func TestSeriesStatusPingsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "series.points[].statusPings", func(q Queries) string { return q.SeriesStatusPings }, map[string]string{
		"24h": `sum(increase(lanius_handshakes_total{job="lanius",intent="status"}[1h]))`,
		"7d":  `sum(increase(lanius_handshakes_total{job="lanius",intent="status"}[6h]))`,
		"30d": `sum(increase(lanius_handshakes_total{job="lanius",intent="status"}[1d]))`,
	})
}

func TestSeriesLoginsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "series.points[].logins", func(q Queries) string { return q.SeriesLogins }, map[string]string{
		"24h": `sum(increase(lanius_logins_total{job="lanius"}[1h]))`,
		"7d":  `sum(increase(lanius_logins_total{job="lanius"}[6h]))`,
		"30d": `sum(increase(lanius_logins_total{job="lanius"}[1d]))`,
	})
}

func TestTopCountriesQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "topCountries", func(q Queries) string { return q.TopCountries }, map[string]string{
		"24h": `topk(10, sum by (country) (increase(lanius_handshakes_total{job="lanius",country!="unknown"}[24h])))`,
		"7d":  `topk(10, sum by (country) (increase(lanius_handshakes_total{job="lanius",country!="unknown"}[7d])))`,
		"30d": `topk(10, sum by (country) (increase(lanius_handshakes_total{job="lanius",country!="unknown"}[30d])))`,
	})
}

func TestTopClientBrandsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "topClientBrands", func(q Queries) string { return q.TopClientBrands }, map[string]string{
		"24h": `topk(10, sum by (brand) (increase(lanius_client_brands_total{job="lanius"}[24h])))`,
		"7d":  `topk(10, sum by (brand) (increase(lanius_client_brands_total{job="lanius"}[7d])))`,
		"30d": `topk(10, sum by (brand) (increase(lanius_client_brands_total{job="lanius"}[30d])))`,
	})
}

func TestTopCommandsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "topCommands", func(q Queries) string { return q.TopCommands }, map[string]string{
		"24h": `topk(10, sum by (command) (increase(lanius_commands_total{job="lanius"}[24h])))`,
		"7d":  `topk(10, sum by (command) (increase(lanius_commands_total{job="lanius"}[7d])))`,
		"30d": `topk(10, sum by (command) (increase(lanius_commands_total{job="lanius"}[30d])))`,
	})
}

func TestProtocolVersionsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "protocolVersions", func(q Queries) string { return q.ProtocolVersions }, map[string]string{
		"24h": `topk(10, sum by (protocol_version) (increase(lanius_handshakes_total{job="lanius"}[24h])))`,
		"7d":  `topk(10, sum by (protocol_version) (increase(lanius_handshakes_total{job="lanius"}[7d])))`,
		"30d": `topk(10, sum by (protocol_version) (increase(lanius_handshakes_total{job="lanius"}[30d])))`,
	})
}

func TestPayloadKindsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "payloadKinds", func(q Queries) string { return q.PayloadKinds }, map[string]string{
		"24h": `topk(10, sum by (kind) (increase(lanius_payloads_total{job="lanius"}[24h])))`,
		"7d":  `topk(10, sum by (kind) (increase(lanius_payloads_total{job="lanius"}[7d])))`,
		"30d": `topk(10, sum by (kind) (increase(lanius_payloads_total{job="lanius"}[30d])))`,
	})
}

func TestQueriesUseTheConfiguredJobName(t *testing.T) {
	got := BuildQueries("honeypot-eu", mustRange(t, "7d")).Handshakes
	want := `sum(increase(lanius_handshakes_total{job="honeypot-eu"}[7d]))`
	if got != want {
		t.Errorf("Handshakes with job %q:\n got: %s\nwant: %s", "honeypot-eu", got, want)
	}
}

func TestSimulationPeakQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "simulation.playersPeak", func(q Queries) string { return q.SimPeak }, map[string]string{
		"24h": `max(max_over_time(lanius_simulated_players{job="lanius"}[24h]))`,
		"7d":  `max(max_over_time(lanius_simulated_players{job="lanius"}[7d]))`,
		"30d": `max(max_over_time(lanius_simulated_players{job="lanius"}[30d]))`,
	})
}

func TestSimulationPlayersNowQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "simulation.playersNow", func(q Queries) string { return q.SimPlayersNow }, map[string]string{
		"24h": `max(last_over_time(lanius_simulated_players{job="lanius"}[5m]))`,
		"7d":  `max(last_over_time(lanius_simulated_players{job="lanius"}[5m]))`,
		"30d": `max(last_over_time(lanius_simulated_players{job="lanius"}[5m]))`,
	})
}

func TestSimulationSeriesQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "simulation.points[].players", func(q Queries) string { return q.SimSeries }, map[string]string{
		"24h": `max(max_over_time(lanius_simulated_players{job="lanius"}[1h]))`,
		"7d":  `max(max_over_time(lanius_simulated_players{job="lanius"}[6h]))`,
		"30d": `max(max_over_time(lanius_simulated_players{job="lanius"}[1d]))`,
	})
}

func TestSimulationInteractionsQueryMatchesDesign(t *testing.T) {
	assertQueryForEachRange(t, "simulation.interactions", func(q Queries) string { return q.SimInteractions }, map[string]string{
		"24h": `sum by (kind) (increase(lanius_simulation_interactions_total{job="lanius"}[24h]))`,
		"7d":  `sum by (kind) (increase(lanius_simulation_interactions_total{job="lanius"}[7d]))`,
		"30d": `sum by (kind) (increase(lanius_simulation_interactions_total{job="lanius"}[30d]))`,
	})
}

func TestSimulationPlayerQueriesNeverSumPods(t *testing.T) {
	for _, name := range []string{"24h", "7d", "30d"} {
		q := BuildQueries(testJob, mustRange(t, name))
		for figure, query := range map[string]string{"playersPeak": q.SimPeak, "playersNow": q.SimPlayersNow, "points": q.SimSeries} {
			if strings.Contains(query, "sum(") || strings.Contains(query, "sum by") {
				t.Errorf("simulation.%s query for range %s = %s, want max over pods, not a sum", figure, name, query)
			}
		}
	}
}

func TestSimulationQueriesUseTheConfiguredJobName(t *testing.T) {
	q := BuildQueries("honeypot-eu", mustRange(t, "7d"))
	if want := `max(max_over_time(lanius_simulated_players{job="honeypot-eu"}[7d]))`; q.SimPeak != want {
		t.Errorf("SimPeak with job %q:\n got: %s\nwant: %s", "honeypot-eu", q.SimPeak, want)
	}
	if want := `sum by (kind) (increase(lanius_simulation_interactions_total{job="honeypot-eu"}[7d]))`; q.SimInteractions != want {
		t.Errorf("SimInteractions with job %q:\n got: %s\nwant: %s", "honeypot-eu", q.SimInteractions, want)
	}
}
