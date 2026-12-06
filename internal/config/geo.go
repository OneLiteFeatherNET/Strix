package config

import "strconv"

const (
	envGeoIPCityPath    = "STRIX_GEOIP_CITY_PATH"
	envGeoBackfillBatch = "STRIX_GEO_BACKFILL_BATCH"

	defaultGeoIPCityPath    = "/geo/dbip-city-lite.mmdb"
	defaultGeoBackfillBatch = 500
	minGeoBackfillBatch     = 1
	maxGeoBackfillBatch     = 5000
)

// loadGeo reads the location settings. An empty STRIX_GEOIP_CITY_PATH is a value: it disables the
// lookup, so it does not fall back to the default. The file is not opened here; the start does that.
func loadGeo(lookup func(string) (string, bool)) (path string, batch int, err error) {
	path = defaultGeoIPCityPath
	if value, present := lookup(envGeoIPCityPath); present {
		path = value
	}

	batch = defaultGeoBackfillBatch
	if value, ok := setting(lookup, envGeoBackfillBatch); ok {
		n, err := strconv.Atoi(value)
		if err != nil || n < minGeoBackfillBatch || n > maxGeoBackfillBatch {
			return "", 0, Error{Variable: envGeoBackfillBatch, Reason: "must be a whole number from 1 to 5000"}
		}
		batch = n
	}
	return path, batch, nil
}
