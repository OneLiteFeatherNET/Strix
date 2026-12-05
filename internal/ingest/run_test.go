package ingest_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/store/storetest"
)

func TestRunBacksOffAfterLokiErrorsAndCapsTheWait(t *testing.T) {
	clk := newSignalClock(base)
	lk := &fakeLoki{reply: func(int, loki.Request) ([]loki.Entry, error) {
		return nil, errors.New("loki down")
	}}
	ing := ingest.New(ingest.Options{
		Clock:      clk,
		Logger:     quietLogger(),
		Interval:   30 * time.Second,
		MaxBackoff: 5 * time.Minute,
	}, storetest.NewMemory(), lk, fixedLeader{held: true})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ing.Run(ctx) }()

	// Every failed cycle registers one timer. The cycle runs before its timer is registered, so
	// after the sixth timer six requests have been made.
	want := []time.Duration{30 * time.Second, 60 * time.Second, 120 * time.Second, 240 * time.Second, 5 * time.Minute, 5 * time.Minute}
	for n, w := range want {
		if got := <-clk.waits; got != w {
			t.Fatalf("wait after failure %d = %v, want %v", n+1, got, w)
		}
		if n < len(want)-1 {
			clk.Advance(w)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run returned %v, want nil after cancel", err)
	}
	if n := len(lk.Requests()); n != len(want) {
		t.Errorf("Loki requests = %d, want %d, one per cycle", n, len(want))
	}
}

func TestRunStartsTheNextCycleAtOnceWhileLinesArePending(t *testing.T) {
	clk := newSignalClock(base)
	lk := pages([]loki.Entry{line(ago(100*time.Second), ingest.EventChat, nil)}) // one full page
	ing := ingest.New(ingest.Options{
		Clock:       clk,
		Logger:      quietLogger(),
		PageLimit:   1,
		MaxRequests: 1,
	}, storetest.NewMemory(), lk, fixedLeader{held: true})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ing.Run(ctx) }()

	// The first cycle returns with lines pending, so the loop must not wait. Only the second,
	// idle cycle registers a timer, and by then both requests were made.
	if got := <-clk.waits; got != 30*time.Second {
		t.Fatalf("wait = %v, want the 30s interval after the idle cycle", got)
	}
	if n := len(lk.Requests()); n != 2 {
		t.Fatalf("Loki requests = %d, want 2: the pending cycle must not wait", n)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run returned %v, want nil after cancel", err)
	}
}
