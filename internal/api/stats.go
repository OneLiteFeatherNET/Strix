package api

import (
	"context"
	"net/http"
	"net/url"

	"github.com/OneLiteFeatherNET/Strix/internal/stats"
)

// handleStats serves GET /v1/stats. The range is kept per name for five minutes; a failed build
// serves the last good document, and 503 when there is none.
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	if !allowRead(w, r) {
		return
	}
	query, err := parseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, errInvalidQuery.Error())
		return
	}
	spec, err := rangeParam(query)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	doc, err := s.statsCache.Get(r.Context(), spec.Name, func(ctx context.Context) (stats.Document, error) {
		built, err := s.stats.Build(ctx, spec)
		if err != nil {
			return stats.Document{}, err
		}
		return withEmptyLists(built), nil
	})
	if err != nil {
		s.log.Error(logStatsUnavailable, "figure", spec.Name)
		writeError(w, http.StatusServiceUnavailable, msgStatsUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, cacheStats, doc)
}

// rangeParam reads the range parameter: 24h, 7d or 30d, 7d when absent.
func rangeParam(q url.Values) (stats.RangeSpec, error) {
	value, present, err := single(q, "range")
	if err != nil {
		return stats.RangeSpec{}, err
	}
	if !present {
		return stats.DefaultRange(), nil
	}
	spec, ok := stats.ParseRange(value)
	if !ok {
		return stats.RangeSpec{}, paramError("range")
	}
	return spec, nil
}

// withEmptyLists replaces the nil top lists and points of doc with empty slices, so that the
// response carries [] and never null, whatever the builder returned.
func withEmptyLists(doc stats.Document) stats.Document {
	if doc.TopCountries == nil {
		doc.TopCountries = []stats.Entry{}
	}
	if doc.TopClientBrands == nil {
		doc.TopClientBrands = []stats.Entry{}
	}
	if doc.TopCommands == nil {
		doc.TopCommands = []stats.Entry{}
	}
	if doc.ProtocolVersions == nil {
		doc.ProtocolVersions = []stats.Entry{}
	}
	if doc.PayloadKinds == nil {
		doc.PayloadKinds = []stats.Entry{}
	}
	if doc.Series.Points == nil {
		doc.Series.Points = []stats.Point{}
	}
	if sim := doc.Simulation; sim != nil {
		if sim.Points == nil {
			sim.Points = []stats.SimPoint{}
		}
		if sim.Interactions == nil {
			sim.Interactions = []stats.Entry{}
		}
	}
	return doc
}
