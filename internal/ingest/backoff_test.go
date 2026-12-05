package ingest

import (
	"testing"
	"time"
)

func TestBackoffDoublesPerFailureAndCapsAtTheLimit(t *testing.T) {
	const base = 30 * time.Second
	const limit = 5 * time.Minute
	tests := []struct {
		failures int
		want     time.Duration
	}{
		{failures: 1, want: 30 * time.Second},
		{failures: 2, want: 60 * time.Second},
		{failures: 3, want: 120 * time.Second},
		{failures: 4, want: 240 * time.Second},
		{failures: 5, want: 300 * time.Second}, // 480s, capped
		{failures: 6, want: 300 * time.Second},
		{failures: 1000, want: 300 * time.Second},
	}
	for _, tt := range tests {
		if got := backoff(base, limit, tt.failures); got != tt.want {
			t.Errorf("backoff after %d failures = %v, want %v", tt.failures, got, tt.want)
		}
	}
}
