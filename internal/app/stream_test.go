package app

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/activity"
)

// fakeNotify is the LISTEN source of the activity stream. Connect reports on connected.
type fakeNotify struct {
	connected chan struct{}
}

// Connect implements activity.Source.
func (n *fakeNotify) Connect(context.Context) error {
	n.connected <- struct{}{}
	return nil
}

// Wait implements activity.Source. It holds the connection until the service stops.
func (n *fakeNotify) Wait(ctx context.Context) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

// Close implements activity.Source.
func (n *fakeNotify) Close(context.Context) error { return nil }

// Compile-time check that the fake is a notification source.
var _ activity.Source = (*fakeNotify)(nil)

func TestActivityStreamIsServedOnceTheSchemaIsReady(t *testing.T) {
	r := start(t, fixture{})
	requireReady(t, r)

	resp, err := r.client.Get(r.url + "/v1/activity/stream")
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", got)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "retry: 3000" {
		t.Errorf("first line = %q (%v), want the retry line", line, err)
	}
}

func TestActivityStreamEndsWhenTheServiceShutsDown(t *testing.T) {
	r := start(t, fixture{})
	requireReady(t, r)

	resp, err := r.client.Get(r.url + "/v1/activity/stream")
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()

	r.cancel()
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Errorf("reading the stream to its end: %v; want a clean end at shutdown", err)
	}
	if err := r.wait(); err != nil {
		t.Errorf("Serve error = %v, want nil", err)
	}
}

func TestActivityListenerConnectsOnlyAfterTheSchemaIsReady(t *testing.T) {
	notify := &fakeNotify{connected: make(chan struct{}, 1)}
	r := start(t, fixture{notify: notify})
	requireReady(t, r)

	select {
	case <-notify.connected:
	case <-time.After(guard):
		t.Fatal("the activity listener did not connect")
	}
}
