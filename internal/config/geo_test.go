package config

import "testing"

func TestLoadDefaultsGeoIPCityPath(t *testing.T) {
	cfg, err := loadEnv(validEnv())
	requireNoError(t, err)

	if cfg.GeoIPCityPath != "/geo/dbip-city-lite.mmdb" {
		t.Fatalf("GeoIPCityPath = %q, want the image path", cfg.GeoIPCityPath)
	}
}

func TestLoadEmptyGeoIPCityPathDisablesTheLookup(t *testing.T) {
	env := validEnv()
	env["STRIX_GEOIP_CITY_PATH"] = ""

	cfg, err := loadEnv(env)
	requireNoError(t, err)

	if cfg.GeoIPCityPath != "" {
		t.Fatalf("GeoIPCityPath = %q, want empty for a disabled lookup", cfg.GeoIPCityPath)
	}
}

func TestLoadAcceptsGeoIPCityPath(t *testing.T) {
	env := validEnv()
	env["STRIX_GEOIP_CITY_PATH"] = "/data/geo/city.mmdb"

	cfg, err := loadEnv(env)
	requireNoError(t, err)

	if cfg.GeoIPCityPath != "/data/geo/city.mmdb" {
		t.Fatalf("GeoIPCityPath = %q, want the configured path", cfg.GeoIPCityPath)
	}
}

func TestLoadDefaultsGeoBackfillBatch(t *testing.T) {
	cfg, err := loadEnv(validEnv())
	requireNoError(t, err)

	if cfg.GeoBackfillBatch != 500 {
		t.Fatalf("GeoBackfillBatch = %d, want 500", cfg.GeoBackfillBatch)
	}
}

func TestLoadAcceptsGeoBackfillBatchBounds(t *testing.T) {
	for _, value := range []string{"1", "5000"} {
		env := validEnv()
		env["STRIX_GEO_BACKFILL_BATCH"] = value

		cfg, err := loadEnv(env)
		requireNoError(t, err)

		if cfg.GeoBackfillBatch < 1 || cfg.GeoBackfillBatch > 5000 {
			t.Fatalf("value %s: GeoBackfillBatch = %d", value, cfg.GeoBackfillBatch)
		}
	}
}

func TestLoadRejectsGeoBackfillBatchOutOfRange(t *testing.T) {
	for _, value := range []string{"0", "5001", "-3", "abc", "1.5"} {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_GEO_BACKFILL_BATCH"] = value

			_, err := loadEnv(env)
			requireConfigError(t, err, "STRIX_GEO_BACKFILL_BATCH")
		})
	}
}
