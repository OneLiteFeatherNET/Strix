package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// groupsQuery is the validated query of GET /v1/groups. Only validated values are kept; the cache key
// is built from them.
type groupsQuery struct {
	by    store.GroupBy
	sort  store.GroupSort
	limit int
}

// parseGroupsQuery validates the query of GET /v1/groups. by is required; sort defaults to bots and
// limit to 50. Unknown parameters are ignored; a repeated known parameter, or an invalid value, is an
// error.
func parseGroupsQuery(raw string) (groupsQuery, error) {
	q, err := parseQuery(raw)
	if err != nil {
		return groupsQuery{}, err
	}
	out := groupsQuery{sort: store.GroupSortBots}

	by, present, err := single(q, "by")
	if err != nil {
		return groupsQuery{}, err
	}
	if !present {
		return groupsQuery{}, paramError("by")
	}
	switch g := store.GroupBy(by); g {
	case store.GroupByASN, store.GroupByCountry, store.GroupByProtocol:
		out.by = g
	default:
		return groupsQuery{}, paramError("by")
	}

	if v, present, err := single(q, "sort"); err != nil {
		return groupsQuery{}, err
	} else if present {
		switch key := store.GroupSort(v); key {
		case store.GroupSortBots, store.GroupSortSessions, store.GroupSortLastSeen:
			out.sort = key
		default:
			return groupsQuery{}, paramError("sort")
		}
	}

	limit, err := limitParam(q)
	if err != nil {
		return groupsQuery{}, err
	}
	out.limit = limit
	return out, nil
}

// cacheKey returns the canonical key of the query: "groups?" and the sorted encoding of the validated
// values, so that two spellings of one request share one entry.
func (q groupsQuery) cacheKey() string {
	v := url.Values{}
	v.Set("by", string(q.by))
	v.Set("sort", string(q.sort))
	v.Set("limit", strconv.Itoa(q.limit))
	return "groups?" + v.Encode()
}

// handleGroups serves GET /v1/groups. The query is validated before the cache is consulted, so an
// invalid request never reaches the cache or the store.
func (s *Server) handleGroups(w http.ResponseWriter, r *http.Request) {
	if !allowRead(w, r) {
		return
	}
	query, err := parseGroupsQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	value, err := s.viewCache.Get(r.Context(), query.cacheKey(), func(ctx context.Context) (any, error) {
		body, err := s.fetchGroups(ctx, query)
		return body, err
	})
	if err != nil {
		s.log.Error(logGroupsUnavailable, "endpoint", "/v1/groups")
		writeError(w, http.StatusServiceUnavailable, msgGroupsUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, cacheBotView, value.(groupsBody))
}

// fetchGroups computes the groups of one query in one store call.
func (s *Server) fetchGroups(ctx context.Context, q groupsQuery) (groupsBody, error) {
	rows, err := s.store.Groups(ctx, store.GroupFilter{By: q.by, Sort: q.sort, Limit: q.limit})
	if err != nil {
		return groupsBody{}, err
	}
	body := groupsBody{GeneratedAt: s.generatedAt(), By: string(q.by), Items: make([]groupItem, 0, len(rows))}
	for _, row := range rows {
		body.Items = append(body.Items, newGroupItem(row))
	}
	return body, nil
}
