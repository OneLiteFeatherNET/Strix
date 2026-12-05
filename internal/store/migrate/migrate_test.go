package migrate

import "testing"

func TestParseNameAcceptsVersionedNames(t *testing.T) {
	cases := map[string]int{
		"0001_init.sql":        1,
		"0042_add_index.sql":   42,
		"0100_drop_legacy.sql": 100,
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := parseName(name)
			if err != nil {
				t.Fatalf("parseName(%q) returned error: %v", name, err)
			}
			if got != want {
				t.Fatalf("parseName(%q) = %d, want %d", name, got, want)
			}
		})
	}
}

func TestParseNameRejectsMalformedNames(t *testing.T) {
	names := []string{
		"1_init.sql",         // version not padded to four digits
		"00001_init.sql",     // five digits
		"0001-init.sql",      // missing underscore
		"0001_.sql",          // empty description
		"0001_Init.sql",      // upper case in the description
		"0001_init init.sql", // space in the description
		"0001_init.txt",      // not an SQL file
		"0000_zero.sql",      // version zero
		"+001_init.sql",      // sign instead of a digit
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			if v, err := parseName(name); err == nil {
				t.Fatalf("parseName(%q) = %d, want an error", name, v)
			}
		})
	}
}

func TestEmbeddedMigrationsParse(t *testing.T) {
	ms, err := load()
	if err != nil {
		t.Fatalf("load returned error: %v", err)
	}
	if len(ms) == 0 {
		t.Fatal("no migrations are embedded")
	}
}

func TestEmbeddedMigrationVersionsAreUniqueAndAscending(t *testing.T) {
	ms, err := load()
	if err != nil {
		t.Fatalf("load returned error: %v", err)
	}
	for i := 1; i < len(ms); i++ {
		if ms[i].version <= ms[i-1].version {
			t.Fatalf("migration %s (version %d) does not come after %s (version %d)",
				ms[i].name, ms[i].version, ms[i-1].name, ms[i-1].version)
		}
	}
}

func TestEmbeddedMigrationsStartWithInitialSchema(t *testing.T) {
	ms, err := load()
	if err != nil {
		t.Fatalf("load returned error: %v", err)
	}
	if ms[0].name != "0001_init.sql" {
		t.Fatalf("first migration is %q, want 0001_init.sql", ms[0].name)
	}
}

func TestLatestVersionIsTheHighestEmbeddedVersion(t *testing.T) {
	ms, err := load()
	if err != nil {
		t.Fatalf("load returned error: %v", err)
	}
	latest, err := LatestVersion()
	if err != nil {
		t.Fatalf("LatestVersion returned error: %v", err)
	}
	if latest != ms[len(ms)-1].version {
		t.Fatalf("LatestVersion() = %d, want %d", latest, ms[len(ms)-1].version)
	}
}
