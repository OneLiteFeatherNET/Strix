//go:build integration

package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/activity"
	"github.com/OneLiteFeatherNET/Strix/internal/api"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
	"github.com/OneLiteFeatherNET/Strix/internal/store/postgres"
)

// connectedSource is a notify source that reports when its LISTEN is in place, so that the test
// writes its batch only after the listener can receive the notification.
type connectedSource struct {
	*postgres.NotifySource
	connected chan struct{}
}

// Connect implements activity.Source.
func (c connectedSource) Connect(ctx context.Context) error {
	if err := c.NotifySource.Connect(ctx); err != nil {
		return err
	}
	close(c.connected)
	return nil
}

// TestStreamDeliversABotChangeFromTheDatabase runs the path of one change end to end: a batch is
// committed, PostgreSQL notifies the LISTEN connection, the listener loads the bot through the list
// query and the open stream receives the same item that GET /v1/bots serves.
func TestStreamDeliversABotChangeFromTheDatabase(t *testing.T) {
	serverDSN := startPostgresServer(t)
	pool := newFreshDatabase(t, serverDSN)
	st := postgres.New(pool)
	// The listener needs the connection string of the test database, not of the server default.
	dsn := databaseURLOf(t, serverDSN, pool.Config().ConnConfig.Database)

	broker := activity.NewBroker(activity.Options{Clock: clock.System{}})
	t.Cleanup(broker.Close)
	src := connectedSource{NotifySource: postgres.NewNotifySource(dsn), connected: make(chan struct{})}
	listener := activity.NewListener(activity.ListenerOptions{
		Source: src,
		Loader: api.NewBotLoader(st, nil, api.RateLimitView{}),
		Broker: broker,
		Logger: slog.New(slog.DiscardHandler),
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		listener.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case <-src.connected:
	case <-time.After(notifyWait):
		t.Fatal("the listener did not connect")
	}

	h := api.New(api.Options{Store: st, Stats: noStats{}, Clock: clock.System{}, Activity: broker}).Handler()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)

	streamCtx, cancelStream := context.WithTimeout(t.Context(), notifyWait)
	defer cancelStream()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, server.URL+"/v1/activity/stream", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()

	// The headers arrive only after the subscription exists, so the batch below reaches this stream.
	ip := netip.MustParseAddr(bot1)
	batch := store.Batch{
		Sessions: []store.SessionUpdate{{SessionID: sessionStatus, IP: ip, StartedAt: testNow, Stage: store.StagePing}},
		Events:   []store.Event{{DedupKey: []byte("stream-e2e"), SessionID: sessionStatus, IP: ip, Time: testNow, Kind: "handshake"}},
	}
	if _, err := st.WriteBatch(ctx, batch); err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}

	data := readBotEvent(t, resp.Body)
	var item struct {
		IP       string `json:"ip"`
		Sessions int    `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(data), &item); err != nil {
		t.Fatalf("event data %q is not JSON: %v", data, err)
	}
	if item.IP != bot1 || item.Sessions != 1 {
		t.Errorf("event data = %q, want the bot %s with one session", data, bot1)
	}

	// The event is the list item plus the two client identity keys, which are null here.
	var listBody struct {
		Items []map[string]any `json:"items"`
	}
	var streamObj map[string]any
	if err := json.Unmarshal([]byte(data), &streamObj); err != nil {
		t.Fatalf("event data %q is not an object: %v", data, err)
	}
	delete(streamObj, "clientUuid")
	delete(streamObj, "clientUuidKind")
	list := serve(h, "/v1/bots")
	if err := json.Unmarshal(list.Body.Bytes(), &listBody); err != nil || len(listBody.Items) != 1 {
		t.Fatalf("GET /v1/bots = %q, want one item", list.Body.String())
	}
	if !reflect.DeepEqual(streamObj, listBody.Items[0]) {
		t.Errorf("GET /v1/bots item without the identity keys = %v, want the streamed item %v", listBody.Items[0], streamObj)
	}
}

// notifyWait bounds the wait for the listener and the stream. It only fails a test that would hang.
const notifyWait = 10 * time.Second

// readBotEvent reads the stream until one bot event and returns its data line.
func readBotEvent(t *testing.T, body io.Reader) string {
	t.Helper()
	sc := bufio.NewScanner(body)
	inBot := false
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "event: bot":
			inBot = true
		case inBot && strings.HasPrefix(line, "data: "):
			return strings.TrimPrefix(line, "data: ")
		}
	}
	t.Fatalf("stream ended before a bot event: %v", sc.Err())
	return ""
}

// databaseURLOf returns the connection string of database name on the server of serverDSN.
func databaseURLOf(t *testing.T, serverDSN, name string) string {
	t.Helper()
	u, err := url.Parse(serverDSN)
	if err != nil {
		t.Fatalf("parse connection string: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}
