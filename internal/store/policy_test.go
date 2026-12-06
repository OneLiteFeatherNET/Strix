package store

import (
	"testing"
	"time"
)

// policyNow is the injected time of every test in this file.
var policyNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

// defaultPolicy is the schedule of the design: 1 h, 6 h, 24 h, 7 d, 30 d with a 30-day lookback.
func defaultPolicy() BanPolicy {
	return BanPolicy{
		Durations: []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour, 168 * time.Hour, 720 * time.Hour},
		Lookback:  720 * time.Hour,
	}
}

func TestDurationFollowsScheduleForOffenseNumbersOneToFive(t *testing.T) {
	p := defaultPolicy()
	want := []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour, 168 * time.Hour, 720 * time.Hour}
	for n, w := range want {
		if got := p.Duration(n + 1); got != w {
			t.Errorf("Duration(%d) = %v, want %v", n+1, got, w)
		}
	}
}

func TestDurationStaysAtLastEntryForLargeNumbers(t *testing.T) {
	p := defaultPolicy()
	for _, n := range []int{6, 40} {
		if got := p.Duration(n); got != 720*time.Hour {
			t.Errorf("Duration(%d) = %v, want 30 days", n, got)
		}
	}
}

func TestNumberCountsDetectionsInsideTheLookback(t *testing.T) {
	p := defaultPolicy()
	detections := []time.Time{policyNow.Add(-10 * 24 * time.Hour), policyNow.Add(-2 * time.Hour)}
	if got := p.NumberAt(detections, policyNow); got != 3 {
		t.Errorf("NumberAt = %d, want 3 (two earlier detections in the window)", got)
	}
}

func TestNumberIgnoresDetectionExactlyAtTheLookbackEdge(t *testing.T) {
	p := defaultPolicy()
	edge := policyNow.Add(-p.Lookback)
	if got := p.NumberAt([]time.Time{edge}, policyNow); got != 1 {
		t.Errorf("NumberAt with a detection exactly at now-lookback = %d, want 1", got)
	}
}

func TestNumberCountsDetectionOneSecondInsideTheLookback(t *testing.T) {
	p := defaultPolicy()
	inside := policyNow.Add(-p.Lookback).Add(time.Second)
	if got := p.NumberAt([]time.Time{inside}, policyNow); got != 2 {
		t.Errorf("NumberAt with a detection one second inside = %d, want 2", got)
	}
}

func TestNumberRestartsWhenLastDetectionIsOutsideTheLookback(t *testing.T) {
	p := defaultPolicy()
	old := policyNow.Add(-31 * 24 * time.Hour)
	if got := p.NumberAt([]time.Time{old}, policyNow); got != 1 {
		t.Errorf("NumberAt after a detection 31 days ago = %d, want 1", got)
	}
}
