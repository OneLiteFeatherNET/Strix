package stats

import (
	"testing"
	"time"
)

func TestParseRangeAccepts24hWithHourlySteps(t *testing.T) {
	got, ok := ParseRange("24h")
	if !ok {
		t.Fatalf("ParseRange(%q) ok = false, want true", "24h")
	}
	want := RangeSpec{Name: "24h", Window: 24 * time.Hour, Step: time.Hour, StepName: "1h"}
	if got != want {
		t.Errorf("ParseRange(%q) = %+v, want %+v", "24h", got, want)
	}
}

func TestParseRangeAccepts7dWithSixHourSteps(t *testing.T) {
	got, ok := ParseRange("7d")
	if !ok {
		t.Fatalf("ParseRange(%q) ok = false, want true", "7d")
	}
	want := RangeSpec{Name: "7d", Window: 168 * time.Hour, Step: 6 * time.Hour, StepName: "6h"}
	if got != want {
		t.Errorf("ParseRange(%q) = %+v, want %+v", "7d", got, want)
	}
}

func TestParseRangeAccepts30dWithDailySteps(t *testing.T) {
	got, ok := ParseRange("30d")
	if !ok {
		t.Fatalf("ParseRange(%q) ok = false, want true", "30d")
	}
	want := RangeSpec{Name: "30d", Window: 720 * time.Hour, Step: 24 * time.Hour, StepName: "1d"}
	if got != want {
		t.Errorf("ParseRange(%q) = %+v, want %+v", "30d", got, want)
	}
}

func TestParseRangeRejectsAnyOtherName(t *testing.T) {
	for _, name := range []string{"", "1y", "90d", "7D", "24H", " 7d", "7d ", "1h", "168h"} {
		if got, ok := ParseRange(name); ok {
			t.Errorf("ParseRange(%q) = %+v, true; want false", name, got)
		}
	}
}

func TestDefaultRangeIsSevenDays(t *testing.T) {
	got := DefaultRange()
	want := RangeSpec{Name: "7d", Window: 168 * time.Hour, Step: 6 * time.Hour, StepName: "6h"}
	if got != want {
		t.Errorf("DefaultRange() = %+v, want %+v", got, want)
	}
}
