package geo

import (
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
)

// testBuild is the build time of the generated test databases.
var testBuild = time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

// testRecord is one network of a generated database with its location.
type testRecord struct {
	network string
	lat     float64
	lon     float64
}

// writeTestDB writes a small MaxMind-format database with the given records to a temporary file and
// returns its path. The record layout follows the DB-IP City Lite schema for the location; the city
// name is added so that a test can see that it is never read into the result.
func writeTestDB(t *testing.T, build time.Time, records ...testRecord) string {
	t.Helper()
	tree, err := mmdbwriter.New(mmdbwriter.Options{
		DatabaseType: "DBIP-City-Lite",
		IPVersion:    6,
		RecordSize:   24,
		// The test networks are documentation ranges, which the writer reserves by default.
		IncludeReservedNetworks: true,
		BuildEpoch:              build.Unix(),
		Languages:               []string{"en"},
	})
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}
	for _, r := range records {
		_, network, err := net.ParseCIDR(r.network)
		if err != nil {
			t.Fatalf("parse network %s: %v", r.network, err)
		}
		value := mmdbtype.Map{
			"location": mmdbtype.Map{
				"latitude":  mmdbtype.Float64(r.lat),
				"longitude": mmdbtype.Float64(r.lon),
			},
			"city": mmdbtype.Map{
				"names": mmdbtype.Map{"en": mmdbtype.String("Helsinki")},
			},
		}
		if err := tree.Insert(network, value); err != nil {
			t.Fatalf("insert %s: %v", r.network, err)
		}
	}
	path := filepath.Join(t.TempDir(), "dbip-city-lite.mmdb")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create database file: %v", err)
	}
	defer f.Close()
	if _, err := tree.WriteTo(f); err != nil {
		t.Fatalf("write database: %v", err)
	}
	return path
}

// openTestDB writes a database with the records and opens it.
func openTestDB(t *testing.T, records ...testRecord) *DB {
	t.Helper()
	db, err := Open(writeTestDB(t, testBuild, records...))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestRound1RoundsHalfAwayFromZero(t *testing.T) {
	cases := []struct {
		name  string
		value float64
		limit float64
		want  float64
	}{
		{"fraction below half rounds down", 60.2349, 90, 60.2},
		{"negative half rounds away from zero", -0.05, 180, -0.1},
		{"positive half rounds up", 0.05, 180, 0.1},
		{"value near the pole rounds to the limit", 89.96, 90, 90},
		{"lower limit stays", -180, 180, -180},
		{"zero stays zero", 0, 90, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Round1(tc.value, tc.limit)
			if err != nil {
				t.Fatalf("Round1(%v, %v) returned error: %v", tc.value, tc.limit, err)
			}
			if got != tc.want {
				t.Fatalf("Round1(%v, %v) = %v, want %v", tc.value, tc.limit, got, tc.want)
			}
		})
	}
}

func TestRound1NeverReturnsNegativeZero(t *testing.T) {
	got, err := Round1(-0.04, 90)
	if err != nil {
		t.Fatalf("Round1 returned error: %v", err)
	}
	if math.Signbit(got) {
		t.Fatalf("Round1(-0.04) = %v with a negative sign; JSON would write -0", got)
	}
}

func TestRound1RejectsValuesOutsideTheLimit(t *testing.T) {
	cases := []struct {
		name  string
		value float64
		limit float64
	}{
		{"latitude above 90", 91, 90},
		{"longitude below -180", -180.5, 180},
		{"not a number", math.NaN(), 90},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Round1(tc.value, tc.limit)
			if err == nil {
				t.Fatalf("Round1(%v, %v) = %v, want an error", tc.value, tc.limit, got)
			}
		})
	}
}

func TestLookupReturnsRoundedCoordinates(t *testing.T) {
	db := openTestDB(t, testRecord{network: "203.0.113.7/32", lat: 60.2349, lon: 24.9051})

	lat, lon, ok := db.Lookup(netip.MustParseAddr("203.0.113.7"))
	if !ok {
		t.Fatal("Lookup of an address with an entry reported no entry")
	}
	if lat != 60.2 || lon != 24.9 {
		t.Fatalf("Lookup = (%v, %v), want (60.2, 24.9)", lat, lon)
	}
}

func TestLookupWithoutEntryReportsNoEntry(t *testing.T) {
	db := openTestDB(t, testRecord{network: "203.0.113.7/32", lat: 60.2, lon: 24.9})

	_, _, ok := db.Lookup(netip.MustParseAddr("198.51.100.9"))
	if ok {
		t.Fatal("Lookup of an address without an entry reported an entry")
	}
}

func TestLookupTakesIPv6AndMappedAddressesInCanonicalForm(t *testing.T) {
	db := openTestDB(t,
		testRecord{network: "2001:db8::/32", lat: 48.1, lon: 11.6},
		testRecord{network: "203.0.113.7/32", lat: 52.5, lon: 13.4},
	)

	lat, lon, ok := db.Lookup(netip.MustParseAddr("2001:db8::1"))
	if !ok || lat != 48.1 || lon != 11.6 {
		t.Fatalf("IPv6 lookup = (%v, %v, %v), want (48.1, 11.6, true)", lat, lon, ok)
	}
	lat, lon, ok = db.Lookup(netip.MustParseAddr("::ffff:203.0.113.7"))
	if !ok || lat != 52.5 || lon != 13.4 {
		t.Fatalf("IPv4-mapped lookup = (%v, %v, %v), want (52.5, 13.4, true)", lat, lon, ok)
	}
}

func TestLookupOutOfRangeEntryReportsNoEntry(t *testing.T) {
	db := openTestDB(t, testRecord{network: "203.0.113.7/32", lat: 91, lon: 24.9})

	_, _, ok := db.Lookup(netip.MustParseAddr("203.0.113.7"))
	if ok {
		t.Fatal("Lookup of an entry outside the WGS84 range reported an entry")
	}
}

func TestBuildTimeIsTheBuildEpochInUTC(t *testing.T) {
	db, err := Open(writeTestDB(t, testBuild, testRecord{network: "203.0.113.7/32", lat: 1, lon: 1}))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	got := db.BuildTime()
	if !got.Equal(testBuild) {
		t.Fatalf("BuildTime = %v, want %v", got, testBuild)
	}
	if got.Location() != time.UTC {
		t.Fatalf("BuildTime location = %v, want UTC", got.Location())
	}
}

func TestOpenMissingPathNamesThePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.mmdb")

	_, err := Open(path)
	if err == nil {
		t.Fatal("Open of a missing file returned no error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not name the path %q", err, path)
	}
}

func TestOpenFileThatIsNotADatabaseNamesThePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-database.mmdb")
	if err := os.WriteFile(path, []byte("this is plain text, not a MaxMind database"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	_, err := Open(path)
	if err == nil {
		t.Fatal("Open of a file that is not a database returned no error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not name the path %q", err, path)
	}
}
