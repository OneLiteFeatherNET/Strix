// Package prom is a client for the Prometheus HTTP API, as served by Grafana
// Mimir with multitenancy disabled. Requests carry no tenant header.
package prom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const defaultTimeout = 10 * time.Second

// Client queries a Prometheus-compatible HTTP API.
type Client struct {
	base *url.URL
	hc   *http.Client
}

// NewClient returns a Client for the API rooted at base, for example
// http://mimir-gateway.grafana.svc.cluster.local/prometheus. A nil hc selects
// an http.Client with a 10 second timeout. base must not be nil.
func NewClient(base *url.URL, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
	}
	return &Client{base: base, hc: hc}
}

// Sample is one series of an instant vector at the evaluation time.
type Sample struct {
	Labels map[string]string
	Value  float64
}

// Point is one value of a range series.
type Point struct {
	T time.Time
	V float64
}

// Series is one series of a range query, with its points in time order.
type Series struct {
	Labels map[string]string
	Points []Point
}

// Instant evaluates query at the instant at and returns the resulting vector.
// An empty result is an empty slice and no error.
func (c *Client) Instant(ctx context.Context, query string, at time.Time) ([]Sample, error) {
	params := url.Values{}
	params.Set("query", query)
	params.Set("time", unixSeconds(at))

	raw, err := c.do(ctx, "query", params, "vector")
	if err != nil {
		return nil, err
	}
	var items []struct {
		Metric map[string]string `json:"metric"`
		Value  []json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, &DecodeError{Err: err}
	}
	samples := make([]Sample, 0, len(items))
	for _, item := range items {
		_, v, err := parsePair(item.Value)
		if err != nil {
			return nil, &DecodeError{Err: err}
		}
		samples = append(samples, Sample{Labels: item.Metric, Value: v})
	}
	return samples, nil
}

// Range evaluates query at every step between start and end and returns the
// resulting matrix. An empty result is an empty slice and no error.
func (c *Client) Range(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]Series, error) {
	params := url.Values{}
	params.Set("query", query)
	params.Set("start", unixSeconds(start))
	params.Set("end", unixSeconds(end))
	params.Set("step", strconv.FormatFloat(step.Seconds(), 'f', -1, 64))

	raw, err := c.do(ctx, "query_range", params, "matrix")
	if err != nil {
		return nil, err
	}
	var items []struct {
		Metric map[string]string   `json:"metric"`
		Values [][]json.RawMessage `json:"values"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, &DecodeError{Err: err}
	}
	series := make([]Series, 0, len(items))
	for _, item := range items {
		points := make([]Point, 0, len(item.Values))
		for _, pair := range item.Values {
			t, v, err := parsePair(pair)
			if err != nil {
				return nil, &DecodeError{Err: err}
			}
			points = append(points, Point{T: t, V: v})
		}
		series = append(series, Series{Labels: item.Metric, Points: points})
	}
	return series, nil
}

// envelope is the response wrapper shared by all Prometheus API endpoints.
type envelope struct {
	Status    string          `json:"status"`
	ErrorType string          `json:"errorType"`
	Error     string          `json:"error"`
	Data      json.RawMessage `json:"data"`
}

// do sends a GET request for the endpoint under /api/v1 and returns the raw
// result of the response once its resultType equals want. A non-2xx response
// is an *HTTPError and its body is not read.
func (c *Client) do(ctx context.Context, endpoint string, params url.Values, want string) (json.RawMessage, error) {
	u := c.base.JoinPath("api", "v1", endpoint)
	u.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, transportError(err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, transportError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &HTTPError{StatusCode: resp.StatusCode}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, transportError(err)
	}

	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, &DecodeError{Err: err}
	}
	switch env.Status {
	case "success":
	case "error":
		return nil, &QueryError{Type: env.ErrorType, Message: env.Error}
	default:
		return nil, &DecodeError{Err: fmt.Errorf("unexpected status %q", env.Status)}
	}

	var data struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return nil, &DecodeError{Err: err}
	}
	if data.ResultType != want {
		return nil, &DecodeError{Err: fmt.Errorf("unexpected resultType %q, want %q", data.ResultType, want)}
	}
	return data.Result, nil
}

// parsePair decodes one [unixSeconds, "value"] pair.
func parsePair(pair []json.RawMessage) (time.Time, float64, error) {
	if len(pair) != 2 {
		return time.Time{}, 0, fmt.Errorf("sample has %d elements, want 2", len(pair))
	}
	var ts float64
	if err := json.Unmarshal(pair[0], &ts); err != nil {
		return time.Time{}, 0, fmt.Errorf("sample timestamp: %w", err)
	}
	var s string
	if err := json.Unmarshal(pair[1], &s); err != nil {
		return time.Time{}, 0, fmt.Errorf("sample value: %w", err)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("sample value: %w", err)
	}
	sec := math.Floor(ts)
	t := time.Unix(int64(sec), int64(math.Round((ts-sec)*1e9))).UTC()
	return t, v, nil
}

// unixSeconds formats t as Unix seconds with a fraction, the form the
// Prometheus API accepts for time, start and end.
func unixSeconds(t time.Time) string {
	return strconv.FormatFloat(float64(t.Unix())+float64(t.Nanosecond())/1e9, 'f', -1, 64)
}

// transportError wraps a failure of the HTTP round trip. The *url.Error that
// the http package returns carries the full request URL, which contains the
// query text, so only its cause is kept. The cause stays in the chain, so
// errors.Is still finds context.Canceled.
func transportError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return fmt.Errorf("prometheus: request failed: %w", err)
}

// HTTPError reports a non-2xx response. The response body is not read, so no
// server text reaches the error.
type HTTPError struct {
	StatusCode int
}

// Error implements error.
func (e *HTTPError) Error() string {
	return fmt.Sprintf("prometheus: HTTP status %d", e.StatusCode)
}

// QueryError reports a response with "status":"error" in its body.
type QueryError struct {
	// Type is the errorType of the response, such as "bad_data".
	Type string
	// Message is the error text of the response. It may echo the query, so
	// Error does not include it.
	Message string
}

// Error implements error.
func (e *QueryError) Error() string {
	return "prometheus: query failed: " + e.Type
}

// DecodeError reports a response that is not valid JSON or does not have the
// expected shape, including an unexpected resultType.
type DecodeError struct {
	// Err is the underlying decoding or shape error.
	Err error
}

// Error implements error.
func (e *DecodeError) Error() string {
	return "prometheus: decode response: " + e.Err.Error()
}

// Unwrap returns the underlying error.
func (e *DecodeError) Unwrap() error {
	return e.Err
}
