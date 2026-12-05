package api_test

import (
	"testing"
)

func TestHealthzReturns200WhileStoresAreDown(t *testing.T) {
	h := newHarness(t)
	h.spy.fail = errStoreDown

	rec := get(t, h.h, "/healthz")

	requireStatus(t, rec, 200)
	if body := decodeObject(t, rec); body["status"] != "ok" {
		t.Errorf("body = %s, want status ok", rec.Body.String())
	}
}

func TestReadyzReturns503BeforeMarkReady(t *testing.T) {
	h := newHarness(t)

	rec := get(t, h.h, "/readyz")

	requireStatus(t, rec, 503)
	if body := decodeObject(t, rec); body["status"] != "not ready" {
		t.Errorf("body = %s, want status not ready", rec.Body.String())
	}
}

func TestReadyzReturns200AfterMarkReady(t *testing.T) {
	h := newHarness(t)
	h.srv.MarkReady()

	rec := get(t, h.h, "/readyz")

	requireStatus(t, rec, 200)
	if body := decodeObject(t, rec); body["status"] != "ready" {
		t.Errorf("body = %s, want status ready", rec.Body.String())
	}
}

func TestReadyzStaysReadyWhileStoreIsDown(t *testing.T) {
	h := newHarness(t)
	h.srv.MarkReady()
	h.spy.fail = errStoreDown

	rec := get(t, h.h, "/readyz")

	requireStatus(t, rec, 200)
}
