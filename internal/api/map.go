package api

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// mapLimit is the most points one map response carries (openspec add-bot-coordinates, honeypot-stats-api).
const mapLimit = 500

// mapRangeCount is the number of ranges of GET /v1/map, and so the number of cached results.
const mapRangeCount = 3

// mapRanges maps the values of the range parameter to their length. The default is 24h.
var mapRanges = map[string]time.Duration{
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// mapBody is the response of GET /v1/map. It carries no address and no bot text.
type mapBody struct {
	GeneratedAt string     `json:"generatedAt"`
	Range       string     `json:"range"`
	Points      []mapPoint `json:"points"`
}

// mapPoint is one point of the map: the bots at one rounded coordinate pair.
type mapPoint struct {
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
	Bots     int     `json:"bots"`
	Sessions int     `json:"sessions"`
	LastSeen string  `json:"lastSeen"`
}

// handleMap serves GET /v1/map. The range is validated before the cache is consulted, so an invalid
// request never reaches the cache or the store. A successful result is kept for five minutes per range.
func (s *Server) handleMap(w http.ResponseWriter, r *http.Request) {
	if !allowRead(w, r) {
		return
	}
	query, err := parseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, errInvalidQuery.Error())
		return
	}
	name, err := mapRangeParam(query)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	body, err := s.mapCache.Get(r.Context(), name, func(ctx context.Context) (mapBody, error) {
		return s.fetchMap(ctx, name)
	})
	if err != nil {
		s.log.Error(logMapUnavailable, "endpoint", "/v1/map")
		writeError(w, http.StatusServiceUnavailable, msgMapUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, cacheStats, body)
}

// mapRangeParam reads the range parameter: 24h, 7d or 30d, 24h when absent.
func mapRangeParam(q url.Values) (string, error) {
	value, present, err := single(q, "range")
	if err != nil {
		return "", err
	}
	if !present {
		return "24h", nil
	}
	if _, ok := mapRanges[value]; !ok {
		return "", paramError("range")
	}
	return value, nil
}

// fetchMap computes the map of one range. The cutoff is the generation time minus the range.
func (s *Server) fetchMap(ctx context.Context, name string) (mapBody, error) {
	now := s.clock.Now()
	points, err := s.store.MapPoints(ctx, now.Add(-mapRanges[name]), mapLimit)
	if err != nil {
		return mapBody{}, err
	}
	out := make([]mapPoint, 0, len(points))
	for _, p := range points {
		out = append(out, newMapPoint(p))
	}
	return mapBody{GeneratedAt: formatTime(now), Range: name, Points: out}, nil
}

// newMapPoint maps one stored point to its API form.
func newMapPoint(p store.MapPoint) mapPoint {
	return mapPoint{
		Lat:      p.Lat,
		Lon:      p.Lon,
		Bots:     p.Bots,
		Sessions: p.Sessions,
		LastSeen: formatTime(p.LastSeen),
	}
}
