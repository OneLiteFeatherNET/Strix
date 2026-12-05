package prom

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	queryText = `sum(increase(lanius_handshakes_total{job="lanius",intent="status"}[24h]))`

	vectorBody = `{"status":"success","data":{"resultType":"vector","result":[` +
		`{"metric":{"job":"lanius","intent":"status"},"value":[1700000000.5,"42"]},` +
		`{"metric":{"job":"lanius"},"value":[1700000000.5,"7.5"]}]}}`

	matrixBody = `{"status":"success","data":{"resultType":"matrix","result":[` +
		`{"metric":{"job":"lanius"},"values":[[1700000000,"1"],[1700003600,"2.5"]]}]}}`

	emptyVectorBody = `{"status":"success","data":{"resultType":"vector","result":[]}}`
	emptyMatrixBody = `{"status":"success","data":{"resultType":"matrix","result":[]}}`
)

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

// fakeMimir starts a fake Mimir gateway that answers every request with status and body. Each request is reported on the returned channel before the response is written. The base URL carries the /prometheus prefix of the production gateway.
func fakeMimir(t *testing.T, status int, body string) (*url.URL, <-chan recorded) {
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
	return mustParse(t, srv.URL+"/prometheus"), seen
}

// blockingMimir starts a backend that holds every request until the client gives up. The returned channel is closed when the first request arrives.
func blockingMimir(t *testing.T) (*url.URL, <-chan struct{}) {
	t.Helper()
	arrived := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(arrived) })
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	return mustParse(t, srv.URL+"/prometheus"), arrived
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

func TestInstantSendsGetToQueryPath(t *testing.T) {
	base, seen := fakeMimir(t, http.StatusOK, emptyVectorBody)
	c := NewClient(base, nil)

	if _, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0)); err != nil {
		t.Fatalf("Instant() error = %v, want nil", err)
	}
	r := received(t, seen)
	if r.method != http.MethodGet {
		t.Errorf("method = %q, want %q", r.method, http.MethodGet)
	}
	if r.path != "/prometheus/api/v1/query" {
		t.Errorf("path = %q, want %q", r.path, "/prometheus/api/v1/query")
	}
}

func TestInstantSendsQueryTextUnchanged(t *testing.T) {
	base, seen := fakeMimir(t, http.StatusOK, emptyVectorBody)
	c := NewClient(base, nil)

	if _, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0)); err != nil {
		t.Fatalf("Instant() error = %v, want nil", err)
	}
	if got := received(t, seen).query.Get("query"); got != queryText {
		t.Errorf("query parameter = %q, want %q", got, queryText)
	}
}

func TestInstantSendsTimeAsUnixSecondsWithFraction(t *testing.T) {
	base, seen := fakeMimir(t, http.StatusOK, emptyVectorBody)
	c := NewClient(base, nil)

	if _, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 500000000)); err != nil {
		t.Fatalf("Instant() error = %v, want nil", err)
	}
	if got := received(t, seen).query.Get("time"); got != "1700000000.5" {
		t.Errorf("time parameter = %q, want %q", got, "1700000000.5")
	}
}

func TestRangeSendsGetToQueryRangePath(t *testing.T) {
	base, seen := fakeMimir(t, http.StatusOK, emptyMatrixBody)
	c := NewClient(base, nil)

	if _, err := c.Range(context.Background(), queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour); err != nil {
		t.Fatalf("Range() error = %v, want nil", err)
	}
	r := received(t, seen)
	if r.method != http.MethodGet {
		t.Errorf("method = %q, want %q", r.method, http.MethodGet)
	}
	if r.path != "/prometheus/api/v1/query_range" {
		t.Errorf("path = %q, want %q", r.path, "/prometheus/api/v1/query_range")
	}
}

func TestRangeSendsQueryTextUnchanged(t *testing.T) {
	base, seen := fakeMimir(t, http.StatusOK, emptyMatrixBody)
	c := NewClient(base, nil)

	if _, err := c.Range(context.Background(), queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour); err != nil {
		t.Fatalf("Range() error = %v, want nil", err)
	}
	if got := received(t, seen).query.Get("query"); got != queryText {
		t.Errorf("query parameter = %q, want %q", got, queryText)
	}
}

func TestRangeSendsStartAndEndAsUnixSeconds(t *testing.T) {
	base, seen := fakeMimir(t, http.StatusOK, emptyMatrixBody)
	c := NewClient(base, nil)

	if _, err := c.Range(context.Background(), queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour); err != nil {
		t.Fatalf("Range() error = %v, want nil", err)
	}
	q := received(t, seen).query
	if got := q.Get("start"); got != "1700000000" {
		t.Errorf("start parameter = %q, want %q", got, "1700000000")
	}
	if got := q.Get("end"); got != "1700003600" {
		t.Errorf("end parameter = %q, want %q", got, "1700003600")
	}
}

func TestRangeSendsStepInSeconds(t *testing.T) {
	base, seen := fakeMimir(t, http.StatusOK, emptyMatrixBody)
	c := NewClient(base, nil)

	if _, err := c.Range(context.Background(), queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour); err != nil {
		t.Fatalf("Range() error = %v, want nil", err)
	}
	if got := received(t, seen).query.Get("step"); got != "3600" {
		t.Errorf("step parameter = %q, want %q", got, "3600")
	}
}

func TestInstantDecodesVectorSamples(t *testing.T) {
	base, _ := fakeMimir(t, http.StatusOK, vectorBody)
	c := NewClient(base, nil)

	samples, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatalf("Instant() error = %v, want nil", err)
	}
	want := []Sample{
		{Labels: map[string]string{"job": "lanius", "intent": "status"}, Value: 42},
		{Labels: map[string]string{"job": "lanius"}, Value: 7.5},
	}
	if !reflect.DeepEqual(samples, want) {
		t.Errorf("Instant() samples = %+v, want %+v", samples, want)
	}
}

func TestRangeDecodesMatrixSeries(t *testing.T) {
	base, _ := fakeMimir(t, http.StatusOK, matrixBody)
	c := NewClient(base, nil)

	series, err := c.Range(context.Background(), queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour)
	if err != nil {
		t.Fatalf("Range() error = %v, want nil", err)
	}
	if len(series) != 1 {
		t.Fatalf("len(series) = %d, want 1", len(series))
	}
	if want := map[string]string{"job": "lanius"}; !reflect.DeepEqual(series[0].Labels, want) {
		t.Errorf("series labels = %v, want %v", series[0].Labels, want)
	}
	points := series[0].Points
	if len(points) != 2 {
		t.Fatalf("len(points) = %d, want 2", len(points))
	}
	wantPoints := []Point{
		{T: time.Unix(1700000000, 0), V: 1},
		{T: time.Unix(1700003600, 0), V: 2.5},
	}
	for i, want := range wantPoints {
		if !points[i].T.Equal(want.T) || points[i].V != want.V {
			t.Errorf("points[%d] = {%v %v}, want {%v %v}", i, points[i].T, points[i].V, want.T, want.V)
		}
	}
}

func TestInstantParsesNaNAndInfinityValues(t *testing.T) {
	body := `{"status":"success","data":{"resultType":"vector","result":[` +
		`{"metric":{"k":"nan"},"value":[1700000000,"NaN"]},` +
		`{"metric":{"k":"pos"},"value":[1700000000,"+Inf"]},` +
		`{"metric":{"k":"neg"},"value":[1700000000,"-Inf"]}]}}`
	base, _ := fakeMimir(t, http.StatusOK, body)
	c := NewClient(base, nil)

	samples, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatalf("Instant() error = %v, want nil", err)
	}
	if len(samples) != 3 {
		t.Fatalf("len(samples) = %d, want 3", len(samples))
	}
	if !math.IsNaN(samples[0].Value) {
		t.Errorf("samples[0].Value = %v, want NaN", samples[0].Value)
	}
	if !math.IsInf(samples[1].Value, 1) {
		t.Errorf("samples[1].Value = %v, want +Inf", samples[1].Value)
	}
	if !math.IsInf(samples[2].Value, -1) {
		t.Errorf("samples[2].Value = %v, want -Inf", samples[2].Value)
	}
}

func TestInstantReturnsEmptySliceForEmptyVector(t *testing.T) {
	base, _ := fakeMimir(t, http.StatusOK, emptyVectorBody)
	c := NewClient(base, nil)

	samples, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatalf("Instant() error = %v, want nil", err)
	}
	if samples == nil || len(samples) != 0 {
		t.Errorf("Instant() samples = %#v, want an empty non-nil slice", samples)
	}
}

func TestRangeReturnsEmptySliceForEmptyMatrix(t *testing.T) {
	base, _ := fakeMimir(t, http.StatusOK, emptyMatrixBody)
	c := NewClient(base, nil)

	series, err := c.Range(context.Background(), queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour)
	if err != nil {
		t.Fatalf("Range() error = %v, want nil", err)
	}
	if series == nil || len(series) != 0 {
		t.Errorf("Range() series = %#v, want an empty non-nil slice", series)
	}
}

func TestInstantHTTP500ReturnsHTTPError(t *testing.T) {
	base, _ := fakeMimir(t, http.StatusInternalServerError, "internal error")
	c := NewClient(base, nil)

	_, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0))
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("Instant() error = %v (%T), want *HTTPError", err, err)
	}
	if httpErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("HTTPError.StatusCode = %d, want %d", httpErr.StatusCode, http.StatusInternalServerError)
	}
}

func TestRangeHTTP500ReturnsHTTPError(t *testing.T) {
	base, _ := fakeMimir(t, http.StatusInternalServerError, "internal error")
	c := NewClient(base, nil)

	_, err := c.Range(context.Background(), queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour)
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("Range() error = %v (%T), want *HTTPError", err, err)
	}
	if httpErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("HTTPError.StatusCode = %d, want %d", httpErr.StatusCode, http.StatusInternalServerError)
	}
}

func TestInstantStatusErrorReturnsQueryError(t *testing.T) {
	body := `{"status":"error","errorType":"bad_data","error":"parse error at char 4"}`
	base, _ := fakeMimir(t, http.StatusOK, body)
	c := NewClient(base, nil)

	_, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0))
	var queryErr *QueryError
	if !errors.As(err, &queryErr) {
		t.Fatalf("Instant() error = %v (%T), want *QueryError", err, err)
	}
	if queryErr.Type != "bad_data" {
		t.Errorf("QueryError.Type = %q, want %q", queryErr.Type, "bad_data")
	}
	if queryErr.Message != "parse error at char 4" {
		t.Errorf("QueryError.Message = %q, want %q", queryErr.Message, "parse error at char 4")
	}
}

func TestRangeStatusErrorReturnsQueryError(t *testing.T) {
	body := `{"status":"error","errorType":"timeout","error":"query timed out"}`
	base, _ := fakeMimir(t, http.StatusOK, body)
	c := NewClient(base, nil)

	_, err := c.Range(context.Background(), queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour)
	var queryErr *QueryError
	if !errors.As(err, &queryErr) {
		t.Fatalf("Range() error = %v (%T), want *QueryError", err, err)
	}
	if queryErr.Type != "timeout" {
		t.Errorf("QueryError.Type = %q, want %q", queryErr.Type, "timeout")
	}
}

func TestInstantInvalidJSONReturnsDecodeError(t *testing.T) {
	base, _ := fakeMimir(t, http.StatusOK, `{"status":`)
	c := NewClient(base, nil)

	_, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0))
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("Instant() error = %v (%T), want *DecodeError", err, err)
	}
}

func TestInstantUnexpectedResultTypeReturnsDecodeError(t *testing.T) {
	base, _ := fakeMimir(t, http.StatusOK, matrixBody)
	c := NewClient(base, nil)

	_, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0))
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("Instant() error = %v (%T), want *DecodeError for a matrix answer to an instant query", err, err)
	}
}

func TestRangeUnexpectedResultTypeReturnsDecodeError(t *testing.T) {
	base, _ := fakeMimir(t, http.StatusOK, vectorBody)
	c := NewClient(base, nil)

	_, err := c.Range(context.Background(), queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour)
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("Range() error = %v (%T), want *DecodeError for a vector answer to a range query", err, err)
	}
}

func TestInstantNonNumericValueReturnsDecodeError(t *testing.T) {
	body := `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"abc"]}]}}`
	base, _ := fakeMimir(t, http.StatusOK, body)
	c := NewClient(base, nil)

	_, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0))
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("Instant() error = %v (%T), want *DecodeError", err, err)
	}
}

func TestInstantCancelledContextMatchesContextCanceled(t *testing.T) {
	base, arrived := blockingMimir(t)
	c := NewClient(base, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-arrived
		cancel()
	}()

	_, err := c.Instant(ctx, queryText, time.Unix(1700000000, 0))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Instant() error = %v, want an error matching context.Canceled", err)
	}
}

func TestRangeCancelledContextMatchesContextCanceled(t *testing.T) {
	base, arrived := blockingMimir(t)
	c := NewClient(base, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-arrived
		cancel()
	}()

	_, err := c.Range(ctx, queryText, time.Unix(1700000000, 0), time.Unix(1700003600, 0), time.Hour)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Range() error = %v, want an error matching context.Canceled", err)
	}
}

func TestInstantTransportErrorOmitsQueryText(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := mustParse(t, srv.URL+"/prometheus")
	srv.Close() // nothing listens on the base URL any more
	c := NewClient(base, nil)

	_, err := c.Instant(context.Background(), queryText, time.Unix(1700000000, 0))
	if err == nil {
		t.Fatal("Instant() error = nil, want a connection error")
	}
	for _, leak := range []string{"lanius", "/api/v1"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error %q contains %q, want no request details", err.Error(), leak)
		}
	}
}

func TestNewClientUsesTenSecondTimeoutWithoutHTTPClient(t *testing.T) {
	c := NewClient(mustParse(t, "http://mimir.invalid/prometheus"), nil)

	if c.hc == nil {
		t.Fatal("NewClient(base, nil) has a nil HTTP client")
	}
	if c.hc.Timeout != 10*time.Second {
		t.Errorf("default HTTP client timeout = %v, want %v", c.hc.Timeout, 10*time.Second)
	}
}
