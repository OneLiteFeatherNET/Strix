package api

import (
	"context"
	"net/http"
	"strconv"
)

// handleActivity serves GET /v1/activity: the newest sessions across all bots, newest first.
func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	if !allowRead(w, r) {
		return
	}
	query, err := parseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, errInvalidQuery.Error())
		return
	}
	limit, err := limitParam(query)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	key := "activity?limit=" + strconv.Itoa(limit)
	value, err := s.viewCache.Get(r.Context(), key, func(ctx context.Context) (any, error) {
		body, err := s.fetchActivity(ctx, limit)
		return body, err
	})
	if err != nil {
		s.log.Error(logActivityUnavailable, "endpoint", "/v1/activity")
		writeError(w, http.StatusServiceUnavailable, msgActivityUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, cacheBotView, value.(activityBody))
}

// fetchActivity reads the newest sessions. Suppressed addresses are left out by the store.
func (s *Server) fetchActivity(ctx context.Context, limit int) (activityBody, error) {
	rows, err := s.store.Activity(ctx, limit)
	if err != nil {
		return activityBody{}, err
	}
	items := make([]activityItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, newActivityItem(row))
	}
	return activityBody{GeneratedAt: s.generatedAt(), Items: items}, nil
}
