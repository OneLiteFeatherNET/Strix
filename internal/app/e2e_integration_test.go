//go:build integration

package app_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/stats"
	"github.com/OneLiteFeatherNET/Strix/internal/store/migrate"
	"github.com/OneLiteFeatherNET/Strix/internal/store/postgres"
)

// Addresses, session identifiers and texts of the fixture. Session identifiers are canonical
// lowercase UUIDs, as the ingester requires.
const (
	bot1       = "192.0.2.10"
	bot2       = "198.51.100.20"
	unknownBot = "203.0.113.99"

	sessionStatus = "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607101"
	sessionLogin  = "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607102"
	sessionChat   = "9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607103"

	passwordText = "hunter2"
	chatText     = "<b>hi</b>"
)

// testNow is the fixed time of the fake clock. The fixture lies after testNow minus the default
// retention (168h) and before testNow minus the default end lag (10s).
var (
	testNow      = time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)
	fixtureStart = time.Date(2026, time.December, 5, 11, 0, 0, 0, time.UTC)
)

// fixtureLine is one Lanius line as Loki holds it: its timestamp and its JSON text.
type fixtureLine struct {
	at   time.Time
	text string
}

// laniusLine renders one Lanius event as the JSON line that the honeypot writes to Loki: a body and
// a flat attributes object, which is the shape the ingester reads. An empty address leaves
// client.address out, as the disconnect lines of Lanius do.
func laniusLine(t *testing.T, at time.Time, event, address, sessionID string, attrs map[string]any) fixtureLine {
	t.Helper()
	all := map[string]any{
		ingest.AttrEvent:     event,
		ingest.AttrSessionID: sessionID,
	}
	if address != "" {
		all[ingest.AttrAddress] = address
	}
	for k, v := range attrs {
		all[k] = v
	}
	raw, err := json.Marshal(struct {
		Body       string         `json:"body"`
		Attributes map[string]any `json:"attributes"`
	}{Body: event, Attributes: all})
	if err != nil {
		t.Fatalf("encode fixture line: %v", err)
	}
	return fixtureLine{at: at, text: string(raw)}
}

// fixtureLines returns the seven Lanius lines of the test, in time order: a status ping from
// bot1, a login from bot1 with a password command, and a chat from bot2.
func fixtureLines(t *testing.T) []fixtureLine {
	t.Helper()
	at := func(d time.Duration) time.Time { return fixtureStart.Add(d) }
	return []fixtureLine{
		laniusLine(t, at(0), ingest.EventHandshake, bot1, sessionStatus, map[string]any{
			ingest.AttrIntent:          ingest.IntentStatus,
			ingest.AttrProtocolVersion: 776,
			ingest.AttrServerAddress:   "play.example.net",
		}),
		laniusLine(t, at(time.Second), ingest.EventDisconnect, bot1, sessionStatus, map[string]any{
			ingest.AttrDurationMs: 1000,
		}),
		laniusLine(t, at(2*time.Second), ingest.EventDisconnect, "", sessionStatus, map[string]any{
			ingest.AttrDurationMs: 1116,
		}),
		laniusLine(t, at(10*time.Minute), ingest.EventHandshake, bot1, sessionLogin, map[string]any{
			ingest.AttrIntent:   "login",
			ingest.AttrUsername: "steve",
			ingest.AttrBrand:    "vanilla",
		}),
		laniusLine(t, at(10*time.Minute+time.Second), ingest.EventCommand, bot1, sessionLogin, map[string]any{
			ingest.AttrCommand: "login",
			ingest.AttrText:    passwordText,
		}),
		laniusLine(t, at(10*time.Minute+2*time.Second), ingest.EventDisconnect, bot1, sessionLogin, map[string]any{
			ingest.AttrDurationMs: 2000,
		}),
		laniusLine(t, at(20*time.Minute), ingest.EventHandshake, bot2, sessionChat, map[string]any{
			ingest.AttrUsername: "alex",
			ingest.AttrBrand:    "fabric",
		}),
		laniusLine(t, at(20*time.Minute+time.Second), ingest.EventChat, bot2, sessionChat, map[string]any{
			ingest.AttrText: chatText,
		}),
	}
}

// lokiStream and lokiReply are the query_range response of the fake Loki.
type lokiStream struct {
	Stream map[string]string `json:"stream"`
	Values [][2]string       `json:"values"`
}

type lokiReply struct {
	Status string `json:"status"`
	Data   struct {
		ResultType string       `json:"resultType"`
		Result     []lokiStream `json:"result"`
	} `json:"data"`
}

// newFakeLoki serves the lines on /loki/api/v1/query_range, inside the requested nanosecond window.
// Any other path or stream selector fails the test. The server is closed when the test ends.
func newFakeLoki(t *testing.T, lines []fixtureLine) *url.URL {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/query_range" {
			t.Errorf("fake Loki: path %q, want /loki/api/v1/query_range", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if got, want := q.Get("query"), `{job="lanius"}`; got != want {
			t.Errorf("fake Loki: query %q, want %q", got, want)
			http.Error(w, "unexpected selector", http.StatusBadRequest)
			return
		}
		start, errStart := strconv.ParseInt(q.Get("start"), 10, 64)
		end, errEnd := strconv.ParseInt(q.Get("end"), 10, 64)
		if errStart != nil || errEnd != nil {
			t.Errorf("fake Loki: start %q or end %q is not a nanosecond timestamp", q.Get("start"), q.Get("end"))
			http.Error(w, "bad window", http.StatusBadRequest)
			return
		}

		values := [][2]string{}
		for _, l := range lines {
			ns := l.at.UnixNano()
			if ns >= start && ns <= end {
				values = append(values, [2]string{strconv.FormatInt(ns, 10), l.text})
			}
		}
		reply := lokiReply{Status: "success"}
		reply.Data.ResultType = "streams"
		reply.Data.Result = []lokiStream{{Stream: map[string]string{"job": "lanius"}, Values: values}}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Errorf("fake Loki: write reply: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse fake Loki URL: %v", err)
	}
	return base
}

// heldLeader is the ingestion lock of the only replica, which holds it.
type heldLeader struct{}

// Acquire implements ingest.Leader.
func (heldLeader) Acquire(context.Context) (bool, error) { return true, nil }

// noStats is the statistics builder of this test. The test reads only the bot views, so the builder
// is never called.
type noStats struct{}

// Build implements api.StatisticsBuilder.
func (noStats) Build(context.Context, stats.RangeSpec) (stats.Document, error) {
	return stats.Document{}, errors.New("statistics are not part of this test")
}

// startPostgresServer starts a PostgreSQL 17 container for the calling test and returns the
// connection string of its default database. The container is terminated when the test ends.
func startPostgresServer(t *testing.T) string {
	t.Helper()
	ctx := t.Context()
	ctr, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("strix"),
		tcpostgres.WithUsername("strix"),
		tcpostgres.WithPassword("strix"),
		tcpostgres.BasicWaitStrategies(),
	)
	if ctr != nil {
		testcontainers.CleanupContainer(t, ctr)
	}
	if err != nil {
		t.Fatalf("start PostgreSQL container: %v", err)
	}
	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("connection string: %v", err)
	}
	return dsn
}

// newFreshDatabase creates an empty database with a random name on the server of dsn, applies the
// migrations and returns a pool on it. The pool is closed when the test ends.
func newFreshDatabase(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("random database name: %v", err)
	}
	name := "strix_" + hex.EncodeToString(suffix[:])

	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to server: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		admin.Close(ctx)
		t.Fatalf("create database: %v", err)
	}
	admin.Close(ctx)

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse connection string: %v", err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := migrate.Up(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pool
}

// Response bodies as this test reads them. Unknown keys are ignored.
type botItem struct {
	IP       string  `json:"ip"`
	Sessions int     `json:"sessions"`
	MaxStage *string `json:"maxStage"`
}

type botList struct {
	Items []botItem `json:"items"`
}

type botDetail struct {
	IP             string        `json:"ip"`
	RecentSessions []sessionItem `json:"recentSessions"`
}

type sessionItem struct {
	SessionID       string      `json:"sessionId"`
	EndedAt         *string     `json:"endedAt"`
	DurationMs      *int        `json:"durationMs"`
	ProtocolVersion *string     `json:"protocolVersion"`
	Events          []eventItem `json:"events"`
}

type eventItem struct {
	Event   string  `json:"event"`
	Command *string `json:"command"`
	Text    *string `json:"text"`
}

// serve sends one GET request to h and returns the recorded response.
func serve(h http.Handler, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// assertStatus fails the test when the response does not have the wanted status.
func assertStatus(t *testing.T, label string, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("%s status = %d, want %d; body %s", label, rec.Code, want, rec.Body.String())
	}
}

// assertNoPassword fails the test when the password text appears anywhere in the response body.
func assertNoPassword(t *testing.T, label string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if bytes.Contains(rec.Body.Bytes(), []byte(passwordText)) {
		t.Errorf("%s body contains the password text; passwords must never be returned", label)
	}
}

// decodeJSON unmarshals body into v and fails the test when the body is not the expected JSON.
func decodeJSON(t *testing.T, label string, body []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(body, v); err != nil {
		t.Fatalf("%s body is not the expected JSON: %v; body %s", label, err, body)
	}
}

// eventsOf returns the events of every session, in the order of the sessions.
func eventsOf(sessions []sessionItem) []eventItem {
	var out []eventItem
	for _, s := range sessions {
		out = append(out, s.Events...)
	}
	return out
}

// sessionWithID returns the session with the given identifier, or nil.
func sessionWithID(sessions []sessionItem, id string) *sessionItem {
	for i := range sessions {
		if sessions[i].SessionID == id {
			return &sessions[i]
		}
	}
	return nil
}

// findEvent returns the first event that match accepts, or nil.
func findEvent(events []eventItem, match func(eventItem) bool) *eventItem {
	for i := range events {
		if match(events[i]) {
			return &events[i]
		}
	}
	return nil
}

// TestIngestedEventsAreServedByTheBotEndpoints copies the fixture from a fake Loki into a fresh
// PostgreSQL with one ingestion cycle, then checks the bodies of GET /v1/bots and GET /v1/bots/{ip}
// (design.md, decision 8 and the response contract).
func TestIngestedEventsAreServedByTheBotEndpoints(t *testing.T) {
	lines := fixtureLines(t)
	lokiURL := newFakeLoki(t, lines)

	pool := newFreshDatabase(t, startPostgresServer(t))
	st := postgres.New(pool)

	clk := clock.NewFake(testNow)
	logger := slog.New(slog.DiscardHandler)
	ing := ingest.New(ingest.Options{Job: "lanius", Clock: clk, Logger: logger},
		st, loki.NewClient(lokiURL, nil), heldLeader{})

	res, err := ing.Cycle(t.Context())
	if err != nil {
		t.Fatalf("ingestion cycle: %v", err)
	}
	if res.Inserted != len(lines) {
		t.Fatalf("ingestion stored %d events, want %d (one per fixture line); skipped by reason: %v",
			res.Inserted, len(lines), res.Skipped)
	}

	h := api.New(api.Options{Store: st, Stats: noStats{}, Clock: clk, Logger: logger}).Handler()

	// The list holds both addresses in full, newest lastSeen first. The password never appears.
	list := serve(h, "/v1/bots")
	assertStatus(t, "GET /v1/bots", list, http.StatusOK)
	assertNoPassword(t, "GET /v1/bots", list)
	var bots botList
	decodeJSON(t, "GET /v1/bots", list.Body.Bytes(), &bots)
	if len(bots.Items) != 2 {
		t.Fatalf("GET /v1/bots has %d items, want 2 (one per address): %s", len(bots.Items), list.Body.String())
	}
	if bots.Items[0].IP != bot2 || bots.Items[1].IP != bot1 {
		t.Errorf("GET /v1/bots order = [%s %s], want [%s %s]: sorted by lastSeen, newest first",
			bots.Items[0].IP, bots.Items[1].IP, bot2, bot1)
	}
	wantSessions := map[string]int{bot1: 2, bot2: 1}
	wantStage := map[string]string{bot1: "login", bot2: "chat_or_command"}
	for _, item := range bots.Items {
		if item.Sessions != wantSessions[item.IP] {
			t.Errorf("GET /v1/bots item %s sessions = %d, want %d", item.IP, item.Sessions, wantSessions[item.IP])
		}
		if item.MaxStage == nil || *item.MaxStage != wantStage[item.IP] {
			t.Errorf("GET /v1/bots item %s maxStage = %v, want %q", item.IP, item.MaxStage, wantStage[item.IP])
		}
	}

	// The first address has two sessions, newest first. Its password command keeps the command name
	// and loses the text.
	first := serve(h, "/v1/bots/"+bot1)
	assertStatus(t, "GET /v1/bots/"+bot1, first, http.StatusOK)
	assertNoPassword(t, "GET /v1/bots/"+bot1, first)
	var detail1 botDetail
	decodeJSON(t, "GET /v1/bots/"+bot1, first.Body.Bytes(), &detail1)
	if len(detail1.RecentSessions) != 2 {
		t.Fatalf("GET /v1/bots/%s recentSessions has %d sessions, want 2", bot1, len(detail1.RecentSessions))
	}
	if got := detail1.RecentSessions[0].SessionID; got != sessionLogin {
		t.Errorf("recentSessions[0] is %s, want the newest session %s", got, sessionLogin)
	}
	if got := detail1.RecentSessions[1].SessionID; got != sessionStatus {
		t.Errorf("recentSessions[1] is %s, want the older session %s", got, sessionStatus)
	}
	// The status session ends with a disconnect that carries no client.address; its address comes from
	// the handshake of the same session. Its protocol version is a JSON number in the handshake.
	statusSession := sessionWithID(detail1.RecentSessions, sessionStatus)
	if statusSession == nil {
		t.Fatalf("GET /v1/bots/%s has no session %s", bot1, sessionStatus)
	}
	if statusSession.EndedAt == nil {
		t.Errorf("session %s endedAt = null, want the time of the disconnect", sessionStatus)
	}
	if statusSession.DurationMs == nil || *statusSession.DurationMs != 1116 {
		t.Errorf("session %s durationMs = %v, want 1116", sessionStatus, statusSession.DurationMs)
	}
	if statusSession.ProtocolVersion == nil || *statusSession.ProtocolVersion != "776" {
		t.Errorf("session %s protocolVersion = %v, want \"776\" from a JSON number", sessionStatus, statusSession.ProtocolVersion)
	}

	loginEvent := findEvent(eventsOf(detail1.RecentSessions), func(e eventItem) bool {
		return e.Command != nil && *e.Command == "login"
	})
	if loginEvent == nil {
		t.Fatalf("GET /v1/bots/%s has no event with command login", bot1)
	}
	if loginEvent.Text != nil {
		t.Errorf("login command text = %q, want null: passwords are never returned", *loginEvent.Text)
	}

	// The chat text is returned as the string that was stored, and the body carries no markup.
	second := serve(h, "/v1/bots/"+bot2)
	assertStatus(t, "GET /v1/bots/"+bot2, second, http.StatusOK)
	var detail2 botDetail
	decodeJSON(t, "GET /v1/bots/"+bot2, second.Body.Bytes(), &detail2)
	chat := findEvent(eventsOf(detail2.RecentSessions), func(e eventItem) bool { return e.Event == "chat" })
	if chat == nil || chat.Text == nil {
		t.Fatalf("GET /v1/bots/%s has no chat event with text", bot2)
	}
	if *chat.Text != chatText {
		t.Errorf("chat text = %q, want %q as stored", *chat.Text, chatText)
	}
	if bytes.Contains(second.Body.Bytes(), []byte("<b>")) {
		t.Errorf("GET /v1/bots/%s body carries the chat text as markup; it must stay a JSON string", bot2)
	}

	// An address without sessions is not found, and the 404 is never cached.
	missing := serve(h, "/v1/bots/"+unknownBot)
	assertStatus(t, "GET /v1/bots/"+unknownBot, missing, http.StatusNotFound)
	if got := missing.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("GET /v1/bots/%s Cache-Control = %q, want no-store", unknownBot, got)
	}
}
