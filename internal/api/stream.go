package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/activity"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// Stream constants (bot-activity-stream spec).
const (
	streamRetry      = "retry: 3000\n\n" // the browser reconnects after 3 seconds
	streamHeartbeat  = 25 * time.Second  // a ping keeps the tunnel from cutting an idle stream
	retryAfterFull   = "30"
	retryAfterClosed = "5"
)

// Fixed texts of the stream error bodies.
const (
	msgStreamsFull       = "too many streams"
	msgStreamsClosing    = "service is shutting down"
	msgStreamUnavailable = "activity stream is temporarily unavailable"
	msgOriginNotAllowed  = "origin not allowed"
	logStreamUnavailable = "activity stream unavailable"
	headerCFConnectingIP = "CF-Connecting-IP"
	headerLastEventID    = "Last-Event-ID"
	contentEventStream   = "text/event-stream"
)

// handleActivityStream serves GET /v1/activity/stream: one bot event for each change, until the
// client goes away, the broker closes the stream or the service shuts down. A stream never replays
// the past; clients load GET /v1/bots first and again after each reconnect.
func (s *Server) handleActivityStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, msgMethodNotAllowed)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if _, ok := s.origins[origin]; !ok {
			writeError(w, http.StatusForbidden, msgOriginNotAllowed)
			return
		}
	}
	if s.activity == nil {
		s.log.Error(logStreamUnavailable)
		writeError(w, http.StatusServiceUnavailable, msgStreamUnavailable)
		return
	}

	sub, err := s.activity.Subscribe(s.clientAddr(r))
	switch {
	case errors.Is(err, activity.ErrClosed):
		w.Header().Set("Retry-After", retryAfterClosed)
		writeError(w, http.StatusServiceUnavailable, msgStreamsClosing)
		return
	case errors.Is(err, activity.ErrFull), errors.Is(err, activity.ErrAddressFull):
		w.Header().Set("Retry-After", retryAfterFull)
		writeError(w, http.StatusTooManyRequests, msgStreamsFull)
		return
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, msgStreamUnavailable)
		return
	}
	defer sub.Close()

	// The heartbeat timer exists before the first flush, so a test that waits for the flush knows the
	// timer is running.
	beat := s.clock.After(streamHeartbeat)

	h := w.Header()
	h.Set("Content-Type", contentEventStream)
	h.Set("Cache-Control", cacheNone)
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	if _, err := io.WriteString(w, streamRetry); err != nil {
		return
	}
	if err := rc.Flush(); err != nil {
		return
	}

	for {
		select {
		case ev, ok := <-sub.Events():
			if !ok {
				return
			}
			if _, err := fmt.Fprintf(w, "id: %d\nevent: bot\ndata: %s\n\n", ev.ID, ev.Data); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		case <-beat:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
			beat = s.clock.After(streamHeartbeat)
		case <-r.Context().Done():
			return
		}
	}
}

// clientAddr returns the address that the stream limits count. The first value of CF-Connecting-IP
// names the client only when the TCP peer is a trusted proxy; otherwise the peer address counts.
func (s *Server) clientAddr(r *http.Request) netip.Addr {
	peer := netip.Addr{}
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		peer = ap.Addr().Unmap()
	}
	cf := r.Header.Get(headerCFConnectingIP)
	if cf == "" || !s.trustsPeer(peer) {
		return peer
	}
	first, _, _ := strings.Cut(cf, ",")
	if addr, err := netip.ParseAddr(strings.TrimSpace(first)); err == nil {
		return addr.Unmap()
	}
	return peer
}

// trustsPeer reports whether peer lies in one of the trusted proxy networks.
func (s *Server) trustsPeer(peer netip.Addr) bool {
	for _, p := range s.trusted {
		if p.Contains(peer) {
			return true
		}
	}
	return false
}

// botLoader loads the list items of changed bots for the activity stream.
type botLoader struct {
	st    store.Store
	clock clock.Clock
	rl    RateLimitView
}

// NewBotLoader returns the loader of the activity stream. Each item is the JSON of the bot list item
// of GET /v1/bots, so the stream and the list cannot diverge. The rate-limit fields use the clock and
// the configuration of rl, as the bot views do.
func NewBotLoader(st store.Store, clk clock.Clock, rl RateLimitView) activity.Loader {
	if clk == nil {
		clk = clock.System{}
	}
	if rl.Lookback <= 0 {
		rl.Lookback = defaultOffenseLookback
	}
	return botLoader{st: st, clock: clk, rl: rl}
}

// streamBotItem is the data of a bot event: an item of GET /v1/bots plus the client identity of the
// bot's most recent session with a UUID (bot-activity-stream spec).
type streamBotItem struct {
	botItem
	ClientUUID     *string `json:"clientUuid"`
	ClientUUIDKind *string `json:"clientUuidKind"`
}

// LoadBots implements activity.Loader.
func (l botLoader) LoadBots(ctx context.Context, addrs []netip.Addr) (map[netip.Addr][]byte, error) {
	rows, err := l.st.BotsByAddress(ctx, addrs, windowOf(l.clock.Now(), l.rl.Lookback))
	if err != nil {
		return nil, err
	}
	out := make(map[netip.Addr][]byte, len(rows))
	for i := range rows {
		row := rows[i]
		gateRateLimit(l.rl.Enabled, &row)
		item := streamBotItem{
			botItem:        newBotItem(row),
			ClientUUID:     row.ClientUUIDPrefix,
			ClientUUIDKind: row.ClientUUIDKind,
		}
		data, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		out[row.IP] = data
	}
	return out, nil
}
