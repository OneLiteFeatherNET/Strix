//go:build integration

package postgres

import "testing"

func TestOnlyOneOfTwoLeadersAcquiresTheLock(t *testing.T) {
	dsn := startServer(t)
	first := NewLeader(dsn)
	second := NewLeader(dsn)
	t.Cleanup(func() { _ = first.Close(t.Context()) })
	t.Cleanup(func() { _ = second.Close(t.Context()) })

	held, err := first.Acquire(t.Context())
	if err != nil || !held {
		t.Fatalf("first leader Acquire = %v, %v; want the lock", held, err)
	}
	held, err = second.Acquire(t.Context())
	if err != nil {
		t.Fatalf("second leader Acquire returned error: %v", err)
	}
	if held {
		t.Fatal("second leader acquired the lock while the first holds it")
	}
}

func TestStandbyAcquiresTheLockAfterTheLeaderCloses(t *testing.T) {
	dsn := startServer(t)
	first := NewLeader(dsn)
	second := NewLeader(dsn)
	t.Cleanup(func() { _ = second.Close(t.Context()) })

	if held, err := first.Acquire(t.Context()); err != nil || !held {
		t.Fatalf("first leader Acquire = %v, %v; want the lock", held, err)
	}
	if err := first.Close(t.Context()); err != nil {
		t.Fatalf("first leader Close: %v", err)
	}

	held, err := second.Acquire(t.Context())
	if err != nil {
		t.Fatalf("second leader Acquire returned error: %v", err)
	}
	if !held {
		t.Fatal("second leader did not acquire the lock after the first closed")
	}
}
