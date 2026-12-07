package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/config"
	"github.com/OneLiteFeatherNET/Strix/internal/geo"
)

func TestOpenLocatorWithEmptyPathOpensNothing(t *testing.T) {
	opened := false
	open := func(string) (geo.Locator, error) {
		opened = true
		return nil, errors.New("must not be called")
	}

	loc, err := openLocator("", open)
	if err != nil {
		t.Fatalf("openLocator returned error: %v", err)
	}
	if loc != nil {
		t.Fatal("openLocator returned a locator for a disabled lookup")
	}
	if opened {
		t.Fatal("openLocator opened a file for a disabled lookup")
	}
}

func TestOpenLocatorNamesVariableAndPathWhenTheFileCannotBeOpened(t *testing.T) {
	const path = "/data/geo/missing.mmdb"
	open := func(p string) (geo.Locator, error) {
		return nil, errors.New("open " + p + ": no such file or directory")
	}

	_, err := openLocator(path, open)
	if err == nil {
		t.Fatal("openLocator returned no error for a missing file")
	}
	if !strings.Contains(err.Error(), "STRIX_GEOIP_CITY_PATH") || !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not name the variable and the path", err)
	}
}

func TestRunStopsTheStartWhenTheConfiguredDatabaseIsMissing(t *testing.T) {
	env := validEnvironment()
	env["STRIX_GEOIP_CITY_PATH"] = "/nonexistent/dbip-city-lite.mmdb"
	var buf bytes.Buffer

	code := run(t.Context(), logger(&buf), nil, environment(env), &buf)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(buf.String(), "STRIX_GEOIP_CITY_PATH") {
		t.Fatalf("log does not name the variable: %s", buf.String())
	}
}

func TestStartupWarnsOnceWhenTheLocationLookupIsDisabled(t *testing.T) {
	var buf bytes.Buffer
	startupWarnings(logger(&buf), config.Config{GeoIPCityPath: ""})

	if n := strings.Count(buf.String(), "STRIX_GEOIP_CITY_PATH"); n != 1 {
		t.Fatalf("location warning lines = %d, want 1: %s", n, buf.String())
	}
	if !strings.Contains(buf.String(), `"level":"WARN"`) {
		t.Fatalf("location warning is not at WARN level: %s", buf.String())
	}
}

func TestStartupIsSilentAboutLocationWhenTheLookupIsOn(t *testing.T) {
	var buf bytes.Buffer
	startupWarnings(logger(&buf), config.Config{GeoIPCityPath: "/geo/dbip-city-lite.mmdb"})

	if strings.Contains(buf.String(), "STRIX_GEOIP_CITY_PATH") {
		t.Fatalf("startup warns about a lookup that is on: %s", buf.String())
	}
}
