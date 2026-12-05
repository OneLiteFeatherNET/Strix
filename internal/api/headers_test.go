package api_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/stats"
)

const jsonContentType = "application/json; charset=utf-8"

func TestSuccessfulResponsesCarryJSONTypeAndVary(t *testing.T) {
	cases := map[string]string{
		"statistics": "/v1/stats",
		"bot list":   "/v1/bots",
		"bot detail": "/v1/bots/203.0.113.7",
		"activity":   "/v1/activity",
		"liveness":   "/healthz",
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(2)))

			rec := get(t, h.h, target)

			requireStatus(t, rec, 200)
			if got := rec.Header().Get("Content-Type"); got != jsonContentType {
				t.Errorf("Content-Type = %q, want %q", got, jsonContentType)
			}
			if got := rec.Header().Get("Vary"); got != "Origin" {
				t.Errorf("Vary = %q, want Origin", got)
			}
		})
	}
}

func TestStatisticsResponseIsCachedForFiveMinutes(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats")

	requireStatus(t, rec, 200)
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Errorf("Cache-Control = %q, want public, max-age=300", got)
	}
}

func TestBotListResponseIsCachedForSixtySeconds(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/bots")

	requireStatus(t, rec, 200)
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=60" {
		t.Errorf("Cache-Control = %q, want public, max-age=60", got)
	}
}

func TestBotDetailResponseIsCachedForSixtySeconds(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, simpleSession(1, "203.0.113.7", minutesBefore(2)))

	rec := get(t, h.h, "/v1/bots/203.0.113.7")

	requireStatus(t, rec, 200)
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=60" {
		t.Errorf("Cache-Control = %q, want public, max-age=60", got)
	}
}

func TestActivityResponseIsCachedForSixtySeconds(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/activity")

	requireStatus(t, rec, 200)
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=60" {
		t.Errorf("Cache-Control = %q, want public, max-age=60", got)
	}
}

func TestErrorResponsesAreNotCached(t *testing.T) {
	cases := map[string]struct {
		setup  func(h *harness)
		method string
		target string
		status int
	}{
		"400 invalid range": {
			setup:  func(*harness) {},
			method: http.MethodGet, target: "/v1/stats?range=1y", status: 400,
		},
		"404 unknown bot": {
			setup:  func(*harness) {},
			method: http.MethodGet, target: "/v1/bots/198.51.100.9", status: 404,
		},
		"405 wrong method": {
			setup:  func(*harness) {},
			method: http.MethodPost, target: "/v1/stats", status: 405,
		},
		"503 backend down": {
			setup: func(h *harness) {
				h.stats.fn = func(context.Context, stats.RangeSpec) (stats.Document, error) {
					return stats.Document{}, errStoreDown
				}
			},
			method: http.MethodGet, target: "/v1/stats", status: 503,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			c.setup(h)

			rec := do(t, h.h, c.method, c.target)

			requireJSONError(t, rec, c.status)
		})
	}
}

func TestHealthResponsesAreNotCached(t *testing.T) {
	h := newHarness(t)

	live := get(t, h.h, "/healthz")
	notReady := get(t, h.h, "/readyz")
	h.srv.MarkReady()
	ready := get(t, h.h, "/readyz")

	for name, rec := range map[string]*httptest.ResponseRecorder{"healthz": live, "readyz before MarkReady": notReady, "readyz after MarkReady": ready} {
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s Cache-Control = %q, want no-store", name, got)
		}
	}
}

// TestHeadResponseHasSameHeadersAndNoBody runs against a real server, because net/http drops the
// body of a HEAD response only when it serves the request.
func TestHeadResponseHasSameHeadersAndNoBody(t *testing.T) {
	h := newHarness(t)
	srv := httptest.NewServer(h.h)
	defer srv.Close()

	getResp, err := http.Get(srv.URL + "/v1/stats?range=24h")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	getBody, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()

	headResp, err := http.Head(srv.URL + "/v1/stats?range=24h")
	if err != nil {
		t.Fatalf("HEAD: %v", err)
	}
	headBody, _ := io.ReadAll(headResp.Body)
	headResp.Body.Close()

	if headResp.StatusCode != 200 {
		t.Fatalf("HEAD status = %d, want 200", headResp.StatusCode)
	}
	for _, name := range []string{"Content-Type", "Cache-Control", "Vary"} {
		if headResp.Header.Get(name) != getResp.Header.Get(name) {
			t.Errorf("HEAD %s = %q, GET %s = %q; want equal", name, headResp.Header.Get(name), name, getResp.Header.Get(name))
		}
	}
	if len(headBody) != 0 {
		t.Errorf("HEAD body = %d bytes, want none", len(headBody))
	}
	if len(getBody) == 0 {
		t.Errorf("GET body is empty, want the document")
	}
}
