package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/stats"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

// failureWithAddress is a backend failure whose text carries an address, a query and a secret.
// None of it may reach the log.
var failureWithAddress = errors.New("query for 203.0.113.7 failed: password hunter2")

// loggedAPI returns a handler over a store and statistics builder that log to a JSON buffer.
func loggedAPI(t *testing.T, st store.Store) (http.Handler, *bytes.Buffer) {
	t.Helper()
	clk := clock.NewFake(testNow)
	buf := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	srv := api.New(api.Options{
		Store:  st,
		Stats:  echoStats(clk),
		Clock:  clk,
		Logger: logger,
	})
	srv.MarkReady()
	return srv.Handler(), buf
}

// logRecords decodes every JSON line of buf.
func logRecords(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %v", err)
		}
		out = append(out, rec)
	}
	return out
}

// requireOneErrorLine asserts that buf holds exactly one record, at error level, with message msg.
func requireOneErrorLine(t *testing.T, buf *bytes.Buffer, msg string) map[string]any {
	t.Helper()
	records := logRecords(t, buf)
	if len(records) != 1 {
		t.Fatalf("log records = %d, want exactly 1: %s", len(records), buf.String())
	}
	rec := records[0]
	if rec["level"] != "ERROR" || rec["msg"] != msg {
		t.Errorf("log record level/msg = %v/%v, want ERROR/%q", rec["level"], rec["msg"], msg)
	}
	return rec
}

func TestBotViewUnavailableLogsOneErrorLineWithoutAddressOrErrorText(t *testing.T) {
	spy := &spyStore{Store: storetest.NewMemory(), fail: failureWithAddress}
	h, buf := loggedAPI(t, spy)

	rec := get(t, h, "/v1/bots/203.0.113.7")

	requireStatus(t, rec, http.StatusServiceUnavailable)
	requireOneErrorLine(t, buf, "bot view unavailable")
	if strings.Contains(buf.String(), "203.0.113.7") {
		t.Errorf("log contains the address: %s", buf.String())
	}
	if strings.Contains(buf.String(), "hunter2") {
		t.Errorf("log contains the backend error text: %s", buf.String())
	}
}

func TestBotListUnavailableLogsOneLineWithoutQueryText(t *testing.T) {
	spy := &spyStore{Store: storetest.NewMemory(), fail: failureWithAddress}
	h, buf := loggedAPI(t, spy)

	rec := get(t, h, "/v1/bots?q=203.0.113")

	requireStatus(t, rec, http.StatusServiceUnavailable)
	requireOneErrorLine(t, buf, "bot list unavailable")
	if strings.Contains(buf.String(), "203.0.113") {
		t.Errorf("log contains the query text: %s", buf.String())
	}
}

func TestActivityUnavailableLogsOneErrorLine(t *testing.T) {
	spy := &spyStore{Store: storetest.NewMemory(), fail: failureWithAddress}
	h, buf := loggedAPI(t, spy)

	rec := get(t, h, "/v1/activity")

	requireStatus(t, rec, http.StatusServiceUnavailable)
	requireOneErrorLine(t, buf, "activity unavailable")
}

func TestStatisticsUnavailableLogsRangeNameAsFigure(t *testing.T) {
	clk := clock.NewFake(testNow)
	buf := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(buf, nil))
	failing := &fakeStats{fn: func(context.Context, stats.RangeSpec) (stats.Document, error) {
		return stats.Document{}, failureWithAddress
	}}
	srv := api.New(api.Options{Store: storetest.NewMemory(), Stats: failing, Clock: clk, Logger: logger})
	srv.MarkReady()

	rec := get(t, srv.Handler(), "/v1/stats?range=30d")

	requireStatus(t, rec, http.StatusServiceUnavailable)
	record := requireOneErrorLine(t, buf, "statistics unavailable")
	if record["figure"] != "30d" {
		t.Errorf("figure = %v, want the range name 30d", record["figure"])
	}
	if strings.Contains(buf.String(), "hunter2") {
		t.Errorf("log contains the backend error text: %s", buf.String())
	}
}

func TestSuccessfulRequestsLogNothing(t *testing.T) {
	h, buf := loggedAPI(t, storetest.NewMemory())

	requireStatus(t, get(t, h, "/v1/bots"), http.StatusOK)
	requireStatus(t, get(t, h, "/v1/stats?range=7d"), http.StatusOK)

	if buf.Len() != 0 {
		t.Errorf("successful requests logged: %s", buf.String())
	}
}
