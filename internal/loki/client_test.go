package loki

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const logQuery = `{job="lanius"}`

// streamsBody wraps the result of a successful query_range response.
func streamsBody(result string) string {
	return `{"status":"success","data":{"resultType":"streams","result":[` + result + `],"stats":{}}}`
}

// recorded is what a fake backend saw for one request.
type recorded struct {
	method string
	path   string
	query  url.Values
}

// mustParse parses a URL in a test helper and fails the test if it is invalid.
func mustParse(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	return u
}

// fakeLoki starts a fake Loki gateway that answers every request with status and body. Each request is reported on the returned channel before the response is written. The base URL has no /loki suffix, as in production.
func fakeLoki(t *testing.T, status int, body string) (*url.URL, <-chan recorded) {
	t.Helper()
	seen := make(chan recorded, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case seen <- recorded{method: r.Method, path: r.URL.Path, query: r.URL.Query()}:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return mustParse(t, srv.URL), seen
}

// blockingLoki starts a backend that holds every request until the client gives up. The returned channel is closed when the first request arrives.
func blockingLoki(t *testing.T) (*url.URL, <-chan struct{}) {
	t.Helper()
	arrived := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(arrived) })
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	return mustParse(t, srv.URL), arrived
}

// received returns the request the fake backend recorded. The fake sends before it responds, so the request is available once the call under test has returned.
func received(t *testing.T, seen <-chan recorded) recorded {
	t.Helper()
	select {
	case r := <-seen:
		return r
	default:
		t.Fatal("the fake backend received no request")
		return recorded{}
	}
}

// testRequest is the request used by tests that do not inspect its parameters.
func testRequest() Request {
	return Request{
		Query: logQuery,
		Start: time.Unix(1700000000, 0),
		End:   time.Unix(1700003600, 0),
		Limit: 5000,
	}
}

func TestQueryRangeSendsGetToQueryRangePath(t *testing.T) {
	base, seen := fakeLoki(t, http.StatusOK, streamsBody(""))
	c := NewClient(base, nil)

	if _, err := c.QueryRange(context.Background(), testRequest()); err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	r := received(t, seen)
	if r.method != http.MethodGet {
		t.Errorf("method = %q, want %q", r.method, http.MethodGet)
	}
	if r.path != "/loki/api/v1/query_range" {
		t.Errorf("path = %q, want %q", r.path, "/loki/api/v1/query_range")
	}
}

func TestQueryRangeSendsQueryTextUnchanged(t *testing.T) {
	base, seen := fakeLoki(t, http.StatusOK, streamsBody(""))
	c := NewClient(base, nil)

	if _, err := c.QueryRange(context.Background(), testRequest()); err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	if got := received(t, seen).query.Get("query"); got != logQuery {
		t.Errorf("query parameter = %q, want %q", got, logQuery)
	}
}

func TestQueryRangeSendsStartAndEndAsNanoseconds(t *testing.T) {
	base, seen := fakeLoki(t, http.StatusOK, streamsBody(""))
	c := NewClient(base, nil)
	req := Request{
		Query: logQuery,
		Start: time.Unix(1700000000, 0),
		End:   time.Unix(1700003600, 500),
		Limit: 5000,
	}

	if _, err := c.QueryRange(context.Background(), req); err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	q := received(t, seen).query
	if got := q.Get("start"); got != "1700000000000000000" {
		t.Errorf("start parameter = %q, want %q", got, "1700000000000000000")
	}
	if got := q.Get("end"); got != "1700003600000000500" {
		t.Errorf("end parameter = %q, want %q", got, "1700003600000000500")
	}
}

func TestQueryRangeSendsForwardDirection(t *testing.T) {
	base, seen := fakeLoki(t, http.StatusOK, streamsBody(""))
	c := NewClient(base, nil)

	if _, err := c.QueryRange(context.Background(), testRequest()); err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	if got := received(t, seen).query.Get("direction"); got != "forward" {
		t.Errorf("direction parameter = %q, want %q", got, "forward")
	}
}

func TestQueryRangeSendsLimit(t *testing.T) {
	base, seen := fakeLoki(t, http.StatusOK, streamsBody(""))
	c := NewClient(base, nil)

	if _, err := c.QueryRange(context.Background(), testRequest()); err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	if got := received(t, seen).query.Get("limit"); got != "5000" {
		t.Errorf("limit parameter = %q, want %q", got, "5000")
	}
}

func TestQueryRangeDecodesStreamLines(t *testing.T) {
	result := `{"stream":{"job":"lanius"},"values":[` +
		`["1700000000000000000","handshake alpha"],` +
		`["1700000001000000001","disconnect alpha"]]}`
	base, _ := fakeLoki(t, http.StatusOK, streamsBody(result))
	c := NewClient(base, nil)

	entries, err := c.QueryRange(context.Background(), testRequest())
	if err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2", len(entries))
	}
	wantTimes := []time.Time{
		time.Unix(1700000000, 0).UTC(),
		time.Unix(1700000001, 1).UTC(),
	}
	wantLines := []string{"handshake alpha", "disconnect alpha"}
	for i := range entries {
		if !entries[i].Time.Equal(wantTimes[i]) {
			t.Errorf("entries[%d].Time = %v, want %v", i, entries[i].Time, wantTimes[i])
		}
		if entries[i].Line != wantLines[i] {
			t.Errorf("entries[%d].Line = %q, want %q", i, entries[i].Line, wantLines[i])
		}
	}
}

func TestQueryRangeReturnsTimesInUTC(t *testing.T) {
	result := `{"stream":{"job":"lanius"},"values":[["1700000000000000000","line"]]}`
	base, _ := fakeLoki(t, http.StatusOK, streamsBody(result))
	c := NewClient(base, nil)

	entries, err := c.QueryRange(context.Background(), testRequest())
	if err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	if len(entries) != 1 {
		t.Fatalf("len(entries) = %d, want 1", len(entries))
	}
	if entries[0].Time.Location() != time.UTC {
		t.Errorf("entry time location = %v, want UTC", entries[0].Time.Location())
	}
}

func TestQueryRangeMergesStreamsSortedByTime(t *testing.T) {
	result := `{"stream":{"job":"lanius","host":"a"},"values":[` +
		`["1700000000000000000","a0"],["1700000002000000000","a2"]]},` +
		`{"stream":{"job":"lanius","host":"b"},"values":[` +
		`["1700000001000000000","b1"],["1700000003000000000","b3"]]}`
	base, _ := fakeLoki(t, http.StatusOK, streamsBody(result))
	c := NewClient(base, nil)

	entries, err := c.QueryRange(context.Background(), testRequest())
	if err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Line)
	}
	want := []string{"a0", "b1", "a2", "b3"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("lines in order = %v, want %v", got, want)
	}
}

func TestQueryRangeSortsLinesWithEqualTimeByLine(t *testing.T) {
	result := `{"stream":{"host":"a"},"values":[["1700000000000000000","zeta"]]},` +
		`{"stream":{"host":"b"},"values":[["1700000000000000000","alpha"]]}`
	base, _ := fakeLoki(t, http.StatusOK, streamsBody(result))
	c := NewClient(base, nil)

	entries, err := c.QueryRange(context.Background(), testRequest())
	if err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2", len(entries))
	}
	if entries[0].Line != "alpha" || entries[1].Line != "zeta" {
		t.Errorf("lines = [%q %q], want [\"alpha\" \"zeta\"]", entries[0].Line, entries[1].Line)
	}
}

func TestQueryRangeIgnoresStructuredMetadataElements(t *testing.T) {
	result := `{"stream":{"job":"lanius"},"values":[` +
		`["1700000000000000000","line with metadata",{"trace_id":"abc"}]]}`
	base, _ := fakeLoki(t, http.StatusOK, streamsBody(result))
	c := NewClient(base, nil)

	entries, err := c.QueryRange(context.Background(), testRequest())
	if err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	if len(entries) != 1 {
		t.Fatalf("len(entries) = %d, want 1", len(entries))
	}
	if entries[0].Line != "line with metadata" {
		t.Errorf("entries[0].Line = %q, want %q", entries[0].Line, "line with metadata")
	}
}

func TestQueryRangeReturnsEmptySliceForEmptyResult(t *testing.T) {
	base, _ := fakeLoki(t, http.StatusOK, streamsBody(""))
	c := NewClient(base, nil)

	entries, err := c.QueryRange(context.Background(), testRequest())
	if err != nil {
		t.Fatalf("QueryRange() error = %v, want nil", err)
	}
	if entries == nil || len(entries) != 0 {
		t.Errorf("QueryRange() entries = %#v, want an empty non-nil slice", entries)
	}
}

func TestQueryRangeHTTP500ReturnsHTTPError(t *testing.T) {
	base, _ := fakeLoki(t, http.StatusInternalServerError, "internal error")
	c := NewClient(base, nil)

	_, err := c.QueryRange(context.Background(), testRequest())
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("QueryRange() error = %v (%T), want *HTTPError", err, err)
	}
	if httpErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("HTTPError.StatusCode = %d, want %d", httpErr.StatusCode, http.StatusInternalServerError)
	}
}

func TestQueryRangeHTTP400ReturnsHTTPError(t *testing.T) {
	base, _ := fakeLoki(t, http.StatusBadRequest, "parse error at line 1")
	c := NewClient(base, nil)

	_, err := c.QueryRange(context.Background(), testRequest())
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("QueryRange() error = %v (%T), want *HTTPError", err, err)
	}
	if httpErr.StatusCode != http.StatusBadRequest {
		t.Errorf("HTTPError.StatusCode = %d, want %d", httpErr.StatusCode, http.StatusBadRequest)
	}
}

func TestQueryRangeHTTPErrorDoesNotEchoResponseBody(t *testing.T) {
	const bodyMarker = "marker-from-response-body"
	base, _ := fakeLoki(t, http.StatusBadRequest, bodyMarker)
	c := NewClient(base, nil)

	_, err := c.QueryRange(context.Background(), testRequest())
	if err == nil {
		t.Fatal("QueryRange() error = nil, want *HTTPError")
	}
	if strings.Contains(err.Error(), bodyMarker) {
		t.Errorf("error %q echoes the response body, want status only", err.Error())
	}
}

func TestQueryRangeInvalidJSONReturnsDecodeError(t *testing.T) {
	base, _ := fakeLoki(t, http.StatusOK, `{"data":`)
	c := NewClient(base, nil)

	_, err := c.QueryRange(context.Background(), testRequest())
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("QueryRange() error = %v (%T), want *DecodeError", err, err)
	}
}

func TestQueryRangeBadTimestampReturnsDecodeError(t *testing.T) {
	result := `{"stream":{"job":"lanius"},"values":[["not-a-number","line"]]}`
	base, _ := fakeLoki(t, http.StatusOK, streamsBody(result))
	c := NewClient(base, nil)

	_, err := c.QueryRange(context.Background(), testRequest())
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("QueryRange() error = %v (%T), want *DecodeError", err, err)
	}
}

func TestQueryRangeUnexpectedResultTypeReturnsDecodeError(t *testing.T) {
	body := `{"status":"success","data":{"resultType":"matrix","result":[]}}`
	base, _ := fakeLoki(t, http.StatusOK, body)
	c := NewClient(base, nil)

	_, err := c.QueryRange(context.Background(), testRequest())
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("QueryRange() error = %v (%T), want *DecodeError", err, err)
	}
}

func TestQueryRangeCancelledContextMatchesContextCanceled(t *testing.T) {
	base, arrived := blockingLoki(t)
	c := NewClient(base, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-arrived
		cancel()
	}()

	_, err := c.QueryRange(ctx, testRequest())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("QueryRange() error = %v, want an error matching context.Canceled", err)
	}
}

func TestQueryRangeTransportErrorOmitsQueryText(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := mustParse(t, srv.URL)
	srv.Close() // nothing listens on the base URL any more
	c := NewClient(base, nil)

	_, err := c.QueryRange(context.Background(), testRequest())
	if err == nil {
		t.Fatal("QueryRange() error = nil, want a connection error")
	}
	for _, leak := range []string{"lanius", "/loki/api/v1"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error %q contains %q, want no request details", err.Error(), leak)
		}
	}
}

func TestNewClientUsesTenSecondTimeoutWithoutHTTPClient(t *testing.T) {
	c := NewClient(mustParse(t, "http://loki.invalid"), nil)

	if c.hc == nil {
		t.Fatal("NewClient(base, nil) has a nil HTTP client")
	}
	if c.hc.Timeout != 10*time.Second {
		t.Errorf("default HTTP client timeout = %v, want %v", c.hc.Timeout, 10*time.Second)
	}
}
