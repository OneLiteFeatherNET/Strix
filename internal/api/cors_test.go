package api_test

import (
	"testing"
)

func TestAllowedOriginGetsAllowOriginHeader(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats", "Origin", testOrigin)

	requireStatus(t, rec, 200)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != testOrigin {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, testOrigin)
	}
}

func TestOtherOriginGetsNoAllowOriginButTheDocument(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats", "Origin", "https://elsewhere.example.net")

	requireStatus(t, rec, 200)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Access-Control-Allow-Origin = %q, want none for an origin off the list", got)
	}
	if doc := decodeDocument(t, rec.Body.Bytes()); doc.Range != "7d" {
		t.Errorf("range = %q, want the document still served", doc.Range)
	}
}

func TestRequestWithoutOriginGetsNoAllowOriginHeader(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats")

	requireStatus(t, rec, 200)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Access-Control-Allow-Origin = %q, want none without an Origin header", got)
	}
}

func TestAllowOriginMatchesExactly(t *testing.T) {
	// Precondition: the exact origin is on the list, so a missing header below is a real mismatch.
	control := get(t, newHarness(t).h, "/v1/stats", "Origin", testOrigin)
	if got := control.Header().Get("Access-Control-Allow-Origin"); got != testOrigin {
		t.Fatalf("control: Access-Control-Allow-Origin = %q, want %q", got, testOrigin)
	}

	cases := map[string]string{
		"trailing slash": testOrigin + "/",
		"other scheme":   "http://launchpad.example.org",
		"other case":     "https://LAUNCHPAD.example.org",
	}
	for name, origin := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)

			rec := get(t, h.h, "/v1/stats", "Origin", origin)

			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("Access-Control-Allow-Origin = %q for %q, want none", got, origin)
			}
		})
	}
}

func TestAllowOriginIsAlsoSetOnErrorResponses(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/stats?range=1y", "Origin", testOrigin)

	requireJSONError(t, rec, 400)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != testOrigin {
		t.Errorf("Access-Control-Allow-Origin = %q on a 400, want %q", got, testOrigin)
	}
}

func TestVaryOriginIsSetOnErrorResponses(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/v1/bots?limit=0")

	requireJSONError(t, rec, 400)
	if got := rec.Header().Get("Vary"); got != "Origin" {
		t.Errorf("Vary = %q on a 400, want Origin", got)
	}
}
