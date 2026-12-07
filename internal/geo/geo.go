// Package geo looks up an approximate location for a bot address in a local MaxMind-format database.
//
// The service ships with the DB-IP City Lite database (CC BY 4.0) in its image. The lookup runs in
// process and never makes a network request. Only the rounded latitude and longitude leave this
// package; no city, region, postal code or accuracy radius is read into a result.
package geo

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"
)

// Limits of the WGS84 degrees.
const (
	MaxLatitude  = 90
	MaxLongitude = 180
)

// Locator looks up approximate coordinates. DB satisfies it; tests use fakes.
type Locator interface {
	// Lookup returns the rounded latitude and longitude of addr. ok is false when the database has no
	// usable entry for addr.
	Lookup(addr netip.Addr) (lat, lon float64, ok bool)
	// BuildTime returns the build time of the database, in UTC.
	BuildTime() time.Time
}

// errOutOfRange is returned by Round1 for a value outside the WGS84 limit.
var errOutOfRange = errors.New("geo: coordinate out of range")

// Round1 rounds value half away from zero to one decimal place. limit is MaxLatitude or MaxLongitude:
// a value outside [-limit, limit], or a value that is not a number, returns an error. The result is
// never negative zero, so that it marshals as 0.
func Round1(value, limit float64) (float64, error) {
	if !(value >= -limit && value <= limit) {
		return 0, errOutOfRange
	}
	r := math.Round(value*10) / 10
	if r == 0 {
		return 0, nil
	}
	return r, nil
}

// DB is an open database. It is safe for concurrent use.
type DB struct {
	reader *maxminddb.Reader
	built  time.Time
}

var _ Locator = (*DB)(nil)

// Open opens the MaxMind-format database at path. The error names the path and never the content of
// the file.
func Open(path string) (*DB, error) {
	r, err := maxminddb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open geo database %s: %w", path, err)
	}
	return &DB{reader: r, built: r.Metadata.BuildTime().UTC()}, nil
}

// Close releases the file.
func (db *DB) Close() error {
	return db.reader.Close()
}

// BuildTime returns the build time of the database in UTC.
func (db *DB) BuildTime() time.Time {
	return db.built
}

// location is the part of a DB-IP City record that the lookup reads. Pointers tell a missing value
// from a zero one.
type location struct {
	Location *struct {
		Latitude  *float64 `maxminddb:"latitude"`
		Longitude *float64 `maxminddb:"longitude"`
	} `maxminddb:"location"`
}

// Lookup returns the coordinates of addr rounded to one decimal place. An IPv4-mapped IPv6 address is
// looked up as its IPv4 form. It reports ok false when there is no entry, the entry has no location,
// or the location is outside the WGS84 range.
func (db *DB) Lookup(addr netip.Addr) (lat, lon float64, ok bool) {
	addr = addr.Unmap()
	res := db.reader.Lookup(addr)
	if !res.Found() {
		return 0, 0, false
	}
	var rec location
	if err := res.Decode(&rec); err != nil || rec.Location == nil ||
		rec.Location.Latitude == nil || rec.Location.Longitude == nil {
		return 0, 0, false
	}
	lat, errLat := Round1(*rec.Location.Latitude, MaxLatitude)
	lon, errLon := Round1(*rec.Location.Longitude, MaxLongitude)
	if errLat != nil || errLon != nil {
		return 0, 0, false
	}
	return lat, lon, true
}
