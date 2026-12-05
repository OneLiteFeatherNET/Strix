package api_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNonReadMethodsAreRejectedWith405(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			h := newHarness(t)

			rec := do(t, h.h, method, "/v1/stats")

			requireJSONError(t, rec, 405)
			if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
				t.Errorf("Allow = %q, want GET, HEAD", got)
			}
			if n := h.stats.calls.Load(); n != 0 {
				t.Errorf("statistics builder calls = %d, want 0 for a rejected method", n)
			}
		})
	}
}

func TestEveryRouteRejectsPostWith405(t *testing.T) {
	routes := []string{"/v1/stats", "/v1/bots", "/v1/bots/203.0.113.7", "/v1/activity", "/healthz", "/readyz"}
	for _, route := range routes {
		t.Run(route, func(t *testing.T) {
			h := newHarness(t)

			rec := do(t, h.h, http.MethodPost, route)

			requireJSONError(t, rec, 405)
			if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
				t.Errorf("Allow = %q, want GET, HEAD", got)
			}
		})
	}
}

func TestUnknownPathReturnsJSON404(t *testing.T) {
	h := newHarness(t)

	requireJSONError(t, get(t, h.h, "/v1/nothing-here"), 404)
}

func TestSuppressionPathsDoNotExist(t *testing.T) {
	cases := map[string]struct {
		method string
		target string
	}{
		"post suppress":            {http.MethodPost, "/v1/suppress"},
		"post suppress by address": {http.MethodPost, "/v1/suppress/203.0.113.7"},
		"get suppress":             {http.MethodGet, "/v1/suppress"},
		"delete under a bot":       {http.MethodDelete, "/v1/bots/203.0.113.7/suppress"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)

			rec := do(t, h.h, c.method, c.target)

			requireJSONError(t, rec, 404)
		})
	}
}

func TestUncleanPathReturnsJSON404NotRedirect(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/../v1/stats")

	requireJSONError(t, rec, 404)
}

// TestServerWideOptionsIsJSON404NotRedirect covers "OPTIONS *": the router would redirect the path
// "*" to "/*", but the API answers every path that is not a route with a JSON 404.
func TestServerWideOptionsIsJSON404NotRedirect(t *testing.T) {
	h := newHarness(t)
	req := httptest.NewRequest(http.MethodOptions, "/", nil)
	req.URL.Path = "*"
	rec := httptest.NewRecorder()

	h.h.ServeHTTP(rec, req)

	requireJSONError(t, rec, 404)
}
