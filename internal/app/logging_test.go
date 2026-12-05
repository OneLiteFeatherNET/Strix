package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/loki"
)

// logTestSession is the session identifier of the honeypot line of the logging tests.
const logTestSession = "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182"

// logTestText is the text that the honeypot line carries. It must never reach the log.
const logTestText = "marker-chat-text-q7"

// logTestAddress is the address of the honeypot line of the logging tests.
const logTestAddress = "198.51.100.20"

// chatLine returns a Loki entry of a Lanius chat record from addr.
func chatLine(t *testing.T, at time.Time, addr string) loki.Entry {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"body":     "chat",
		"severity": "INFO",
		"attributes": map[string]any{
			"lanius.event":      "chat",
			"client.address":    addr,
			"lanius.session_id": logTestSession,
			"lanius.text":       logTestText,
			"lanius.username":   "bot-name",
		},
		"resources": map[string]any{"service.name": "lanius"},
	})
	if err != nil {
		t.Fatalf("marshal line: %v", err)
	}
	return loki.Entry{Time: at, Line: string(raw)}
}

func TestBotRequestLeavesNoTraceOfTheAddressInTheLog(t *testing.T) {
	lokiFake := &fakeLoki{lines: []loki.Entry{chatLine(t, testNow.Add(-time.Minute), logTestAddress)}}
	r := start(t, fixture{loki: lokiFake})
	requireReady(t, r)

	if code := r.status("/v1/bots/" + logTestAddress); code != http.StatusOK {
		t.Fatalf("GET /v1/bots/{known address} = %d, want 200 so that the check means something", code)
	}

	logs := r.logs.String()
	if !strings.Contains(logs, "ingestion page stored") {
		t.Fatalf("the log holds no ingestion line, so the check is vacuous: %s", logs)
	}
	if strings.Contains(logs, logTestAddress) {
		t.Errorf("the log contains the bot's address: %s", logs)
	}
}

func TestIngestionCycleLogsCountsWithoutLineContent(t *testing.T) {
	lokiFake := &fakeLoki{lines: []loki.Entry{chatLine(t, testNow.Add(-time.Minute), logTestAddress)}}
	r := start(t, fixture{loki: lokiFake})
	requireReady(t, r)

	records := recordsWithMessage(t, r.logs.String(), "ingestion page stored")
	if len(records) != 1 {
		t.Fatalf("ingestion page log lines = %d, want 1: %s", len(records), r.logs.String())
	}
	if got := records[0]["lines"]; got != float64(1) {
		t.Errorf("logged lines = %v, want 1", got)
	}
	if got := records[0]["inserted"]; got != float64(1) {
		t.Errorf("logged inserted = %v, want 1", got)
	}
	logs := r.logs.String()
	for _, forbidden := range []string{logTestAddress, logTestText, logTestSession} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("ingestion log contains %q: %s", forbidden, logs)
		}
	}
}
