package store

import "time"

// NumberAt returns the number of an offense detected at at for an address whose earlier detections
// are given: one plus the detections inside the lookback window. The window is the half-open range
// (at-Lookback, at]: a detection exactly Lookback before at is outside it.
func (p BanPolicy) NumberAt(detections []time.Time, at time.Time) int {
	cutoff := at.Add(-p.Lookback)
	n := 1
	for _, d := range detections {
		if d.After(cutoff) && !d.After(at) {
			n++
		}
	}
	return n
}
