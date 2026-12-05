package stats

import "time"

// RangeSpec is one statistics range of the contract.
type RangeSpec struct {
	// Name is the range name of the request: 24h, 7d or 30d.
	Name string
	// Window is the length of the range.
	Window time.Duration
	// Step is the resolution of the series.
	Step time.Duration
	// StepName is the Prometheus duration of Step, written as the contract names it: 1h, 6h or 1d.
	StepName string
}

// The three ranges of the contract.
var (
	range24h = RangeSpec{Name: "24h", Window: 24 * time.Hour, Step: time.Hour, StepName: "1h"}
	range7d  = RangeSpec{Name: "7d", Window: 168 * time.Hour, Step: 6 * time.Hour, StepName: "6h"}
	range30d = RangeSpec{Name: "30d", Window: 720 * time.Hour, Step: 24 * time.Hour, StepName: "1d"}
)

// ParseRange returns the range of a name of the contract. It reports false for any other name.
func ParseRange(name string) (RangeSpec, bool) {
	switch name {
	case range24h.Name:
		return range24h, true
	case range7d.Name:
		return range7d, true
	case range30d.Name:
		return range30d, true
	default:
		return RangeSpec{}, false
	}
}

// DefaultRange returns the range that GET /v1/stats uses when no range is given: 7d.
func DefaultRange() RangeSpec {
	return range7d
}
