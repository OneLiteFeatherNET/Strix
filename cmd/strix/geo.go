package main

import (
	"fmt"
	"io"
	"log/slog"

	"github.com/OneLiteFeatherNET/Strix/internal/geo"
)

// geoVariable names the setting of the location database. Errors that come from opening it name it.
const geoVariable = "STRIX_GEOIP_CITY_PATH"

// openCityDB opens the City database at path. It is the production opener of openLocator.
func openCityDB(path string) (geo.Locator, error) {
	db, err := geo.Open(path)
	if err != nil {
		return nil, err
	}
	return db, nil
}

// openLocator opens the location database at path with open. An empty path disables the lookup and
// returns a nil locator without opening anything. A database that cannot be opened is an error that
// names the variable and the path.
func openLocator(path string, open func(string) (geo.Locator, error)) (geo.Locator, error) {
	if path == "" {
		return nil, nil
	}
	loc, err := open(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", geoVariable, err)
	}
	return loc, nil
}

// logGeoDisabled logs the one warning of a disabled location lookup.
func logGeoDisabled(logger *slog.Logger) {
	logger.Warn("location lookup is disabled; bots keep null coordinates", "variable", geoVariable)
}

// closeLocator releases a locator that holds a file.
func closeLocator(loc geo.Locator) {
	if c, ok := loc.(io.Closer); ok {
		_ = c.Close()
	}
}
