package api

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/OneLiteFeatherNET/Strix/internal/cache"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// errBotNotFound is the result of a bot detail for an unknown or suppressed address. It is returned
// as uncacheable, so that it is never stored.
var errBotNotFound = errors.New(msgBotNotFound)

// botsQuery is the validated query of GET /v1/bots. Only validated values are kept; the cache key
// is built from them.
type botsQuery struct {
	sort    store.SortKey
	stage   store.Stage // StageNone for any stage
	country string      // "" for any, otherwise two upper-case letters
	query   string      // "" for none; raw text, LIKE metacharacters match literally
	limit   int
	after   *store.Keyset // nil on the first page
}

// parseBotsQuery validates the query of GET /v1/bots. Unknown parameters are ignored; a repeated
// known parameter, or an invalid value, is an error.
func parseBotsQuery(raw string) (botsQuery, error) {
	q, err := parseQuery(raw)
	if err != nil {
		return botsQuery{}, err
	}
	out := botsQuery{sort: store.SortLastSeen}

	if v, present, err := single(q, "sort"); err != nil {
		return botsQuery{}, err
	} else if present {
		switch key := store.SortKey(v); key {
		case store.SortLastSeen, store.SortFirstSeen, store.SortSessions:
			out.sort = key
		default:
			return botsQuery{}, paramError("sort")
		}
	}

	if v, present, err := single(q, "stage"); err != nil {
		return botsQuery{}, err
	} else if present {
		stage, ok := store.ParseStage(v)
		if !ok {
			return botsQuery{}, paramError("stage")
		}
		out.stage = stage
	}

	if v, present, err := single(q, "country"); err != nil {
		return botsQuery{}, err
	} else if present {
		code, ok := countryCode(v)
		if !ok {
			return botsQuery{}, paramError("country")
		}
		out.country = code
	}

	if v, present, err := single(q, "q"); err != nil {
		return botsQuery{}, err
	} else if present {
		if !queryTextValid(v) {
			return botsQuery{}, paramError("q")
		}
		out.query = v
	}

	limit, err := limitParam(q)
	if err != nil {
		return botsQuery{}, err
	}
	out.limit = limit

	if v, present, err := single(q, "cursor"); err != nil {
		return botsQuery{}, err
	} else if present {
		keyset, err := decodeCursor(v, out.sort)
		if err != nil {
			return botsQuery{}, err
		}
		out.after = &keyset
	}
	return out, nil
}

// cacheKey returns the canonical key of the query: "bots?" and the sorted encoding of the validated
// values. Defaults are written out, so that equal requests share one entry. The cursor is encoded
// again from its keyset, so that two spellings of one cursor share one entry too.
func (q botsQuery) cacheKey() string {
	v := url.Values{}
	v.Set("sort", string(q.sort))
	v.Set("limit", strconv.Itoa(q.limit))
	if q.stage != store.StageNone {
		v.Set("stage", q.stage.String())
	}
	if q.country != "" {
		v.Set("country", q.country)
	}
	if q.query != "" {
		v.Set("q", q.query)
	}
	if q.after != nil {
		v.Set("cursor", encodeCursor(q.sort, *q.after))
	}
	return "bots?" + v.Encode()
}

// handleBots serves GET /v1/bots. The query is validated before the cache is consulted, so an
// invalid request never reaches the cache or the store.
func (s *Server) handleBots(w http.ResponseWriter, r *http.Request) {
	if !allowRead(w, r) {
		return
	}
	query, err := parseBotsQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	body, err := s.botsCache.Get(r.Context(), query.cacheKey(), func(ctx context.Context) (botListBody, error) {
		return s.fetchBots(ctx, query)
	})
	if err != nil {
		s.log.Error(logBotsUnavailable, "endpoint", "/v1/bots")
		writeError(w, http.StatusServiceUnavailable, msgBotsUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, cacheBotView, body)
}

// fetchBots reads one page of the bot list. It asks the store for one row more than the limit: the
// extra row only tells whether a next page exists.
func (s *Server) fetchBots(ctx context.Context, q botsQuery) (botListBody, error) {
	rows, err := s.store.ListBots(ctx, store.BotFilter{
		Sort:    q.sort,
		Stage:   q.stage,
		Country: q.country,
		Query:   q.query,
		After:   q.after,
		Limit:   q.limit + 1,
	})
	if err != nil {
		return botListBody{}, err
	}

	body := botListBody{GeneratedAt: s.generatedAt(), Items: make([]botItem, 0, min(len(rows), q.limit))}
	if len(rows) > q.limit {
		rows = rows[:q.limit]
		next := encodeCursor(q.sort, keysetOf(q.sort, rows[len(rows)-1]))
		body.NextCursor = &next
	}
	for _, row := range rows {
		body.Items = append(body.Items, newBotItem(row))
	}
	return body, nil
}

// keysetOf returns the position of bot b in the list sorted by sort.
func keysetOf(sort store.SortKey, b store.BotRow) store.Keyset {
	k := store.Keyset{IP: b.IP}
	switch sort {
	case store.SortFirstSeen:
		k.Time = b.FirstSeen
	case store.SortSessions:
		k.Count = b.Sessions
	default:
		k.Time = b.LastSeen
	}
	return k
}

// handleBot serves GET /v1/bots/{ip}. The address is parsed and shown in canonical form. An unknown
// or suppressed address is 404 and is never cached.
func (s *Server) handleBot(w http.ResponseWriter, r *http.Request) {
	if !allowRead(w, r) {
		return
	}
	addr, err := netip.ParseAddr(r.PathValue("ip"))
	if err != nil || addr.Zone() != "" {
		writeError(w, http.StatusBadRequest, msgInvalidAddress)
		return
	}

	key := "bot?ip=" + addr.String()
	body, err := s.botCache.Get(r.Context(), key, func(ctx context.Context) (botDetailBody, error) {
		return s.fetchBot(ctx, addr)
	})
	switch {
	case errors.Is(err, errBotNotFound):
		writeError(w, http.StatusNotFound, msgBotNotFound)
	case err != nil:
		s.log.Error(logBotUnavailable, "endpoint", "/v1/bots/{ip}")
		writeError(w, http.StatusServiceUnavailable, msgBotUnavailable)
	default:
		writeJSON(w, http.StatusOK, cacheBotView, body)
	}
}

// fetchBot reads one bot with its recent sessions. A missing bot is returned as uncacheable.
func (s *Server) fetchBot(ctx context.Context, addr netip.Addr) (botDetailBody, error) {
	detail, ok, err := s.store.BotDetail(ctx, addr, recentLimit, eventLimit)
	if err != nil {
		return botDetailBody{}, err
	}
	if !ok {
		return botDetailBody{}, cache.Uncacheable(errBotNotFound)
	}
	sessions := detail.Sessions
	if len(sessions) > recentLimit {
		sessions = sessions[:recentLimit]
	}
	body := botDetailBody{
		GeneratedAt:    s.generatedAt(),
		botItem:        newBotItem(detail.Bot),
		RecentSessions: make([]sessionItem, 0, len(sessions)),
	}
	for _, sv := range sessions {
		body.RecentSessions = append(body.RecentSessions, newSessionItem(sv))
	}
	return body, nil
}
