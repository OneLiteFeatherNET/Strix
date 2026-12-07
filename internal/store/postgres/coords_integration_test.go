//go:build integration

package postgres

import (
	"testing"
)

// insertBot inserts one bot row with the given coordinate values, as SQL literals. A literal "NULL"
// stores NULL.
func insertBot(t *testing.T, f fixture, ip, lat, lon string) error {
	t.Helper()
	_, err := f.pool.Exec(t.Context(),
		"INSERT INTO bots (ip, first_seen, last_seen, sessions, max_stage, lat, lon) "+
			"VALUES ($1::inet, now(), now(), 0, 0, "+lat+"::numeric(3,1), "+lon+"::numeric(4,1))", ip)
	return err
}

func TestMigrationKeepsExistingBotsWithoutCoordinates(t *testing.T) {
	f := newFixture(t)
	if err := insertBot(t, f, "203.0.113.7", "NULL", "NULL"); err != nil {
		t.Fatalf("insert bot without coordinates: %v", err)
	}

	var lat, lon, built any
	if err := f.pool.QueryRow(t.Context(),
		"SELECT lat, lon, coords_built_at FROM bots WHERE ip = '203.0.113.7'").Scan(&lat, &lon, &built); err != nil {
		t.Fatalf("read coordinates: %v", err)
	}
	if lat != nil || lon != nil || built != nil {
		t.Fatalf("new coordinate columns = (%v, %v, %v), want all NULL", lat, lon, built)
	}
}

func TestMigrationRejectsLatitudeOutsideTheRange(t *testing.T) {
	f := newFixture(t)
	if err := insertBot(t, f, "203.0.113.7", "90.1", "24.9"); err == nil {
		t.Fatal("a latitude of 90.1 was accepted")
	}
}

func TestMigrationRejectsLongitudeOutsideTheRange(t *testing.T) {
	f := newFixture(t)
	if err := insertBot(t, f, "203.0.113.7", "60.2", "-180.1"); err == nil {
		t.Fatal("a longitude of -180.1 was accepted")
	}
}

func TestMigrationAcceptsTheRangeLimits(t *testing.T) {
	f := newFixture(t)
	if err := insertBot(t, f, "203.0.113.7", "-90", "180"); err != nil {
		t.Fatalf("limits -90 and 180 were rejected: %v", err)
	}
}
