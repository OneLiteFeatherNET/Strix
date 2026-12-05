// Package loki is a client for the Loki HTTP API, single tenant. Requests
// carry no tenant header.
package loki

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const defaultTimeout = 10 * time.Second

// Client queries the Loki HTTP API for log lines.
type Client struct {
	base *url.URL
	hc   *http.Client
}

// NewClient returns a Client for the gateway at base, for example
// http://loki-gateway.grafana.svc.cluster.local. base has no /loki suffix; the
// client appends /loki/api/v1/query_range. A nil hc selects an http.Client with
// a 10 second timeout. base must not be nil.
func NewClient(base *url.URL, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
	}
	return &Client{base: base, hc: hc}
}

// Entry is one log line with its timestamp in UTC.
type Entry struct {
	Time time.Time
	Line string
}

// Request describes a log range query. Results are returned in forward
// direction.
type Request struct {
	// Query is a LogQL log selector, sent unchanged.
	Query string
	// Start and End bound the range; both are sent in nanoseconds.
	Start time.Time
	End   time.Time
	// Limit is the maximum number of lines the server returns.
	Limit int
}

// QueryRange runs a log range query and returns the lines of all streams
// merged and sorted by time, then by line. An empty result is an empty slice
// and no error.
func (c *Client) QueryRange(ctx context.Context, req Request) ([]Entry, error) {
	u := c.base.JoinPath("loki", "api", "v1", "query_range")
	params := url.Values{}
	params.Set("query", req.Query)
	params.Set("start", strconv.FormatInt(req.Start.UnixNano(), 10))
	params.Set("end", strconv.FormatInt(req.End.UnixNano(), 10))
	params.Set("direction", "forward")
	params.Set("limit", strconv.Itoa(req.Limit))
	u.RawQuery = params.Encode()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, transportError(err)
	}
	httpReq.Header.Set("Accept", "application/json")

	resp, err := c.hc.Do(httpReq)
	if err != nil {
		return nil, transportError(err)
	}
	defer resp.Body.Close()

	// Loki answers errors with plain text. The body is not read, so it cannot
	// reach an error message.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &HTTPError{StatusCode: resp.StatusCode}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, transportError(err)
	}
	return decode(body)
}

// decode turns a successful query_range response into sorted entries.
func decode(body []byte) ([]Entry, error) {
	var env struct {
		Data struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Values [][]json.RawMessage `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, &DecodeError{Err: err}
	}
	if env.Data.ResultType != "streams" {
		return nil, &DecodeError{Err: fmt.Errorf("unexpected resultType %q, want %q", env.Data.ResultType, "streams")}
	}

	entries := make([]Entry, 0)
	for _, stream := range env.Data.Result {
		for _, value := range stream.Values {
			entry, err := parseValue(value)
			if err != nil {
				return nil, &DecodeError{Err: err}
			}
			entries = append(entries, entry)
		}
	}
	slices.SortFunc(entries, compareEntries)
	return entries, nil
}

// parseValue decodes one [nanoseconds, line, metadata...] value. Elements
// after the line are structured metadata and are ignored.
func parseValue(value []json.RawMessage) (Entry, error) {
	if len(value) < 2 {
		return Entry{}, fmt.Errorf("log value has %d elements, want at least 2", len(value))
	}
	var ts string
	if err := json.Unmarshal(value[0], &ts); err != nil {
		return Entry{}, fmt.Errorf("log timestamp: %w", err)
	}
	ns, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return Entry{}, fmt.Errorf("log timestamp: %w", err)
	}
	var line string
	if err := json.Unmarshal(value[1], &line); err != nil {
		return Entry{}, fmt.Errorf("log line: %w", err)
	}
	return Entry{Time: time.Unix(0, ns).UTC(), Line: line}, nil
}

// compareEntries orders entries by time, then by line.
func compareEntries(a, b Entry) int {
	if c := a.Time.Compare(b.Time); c != 0 {
		return c
	}
	return strings.Compare(a.Line, b.Line)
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
	return fmt.Errorf("loki: request failed: %w", err)
}

// HTTPError reports a non-2xx response. The response body is not read, so no
// server text reaches the error.
type HTTPError struct {
	StatusCode int
}

// Error implements error.
func (e *HTTPError) Error() string {
	return fmt.Sprintf("loki: HTTP status %d", e.StatusCode)
}

// DecodeError reports a response that is not valid JSON or does not have the
// expected shape, including a bad timestamp.
type DecodeError struct {
	// Err is the underlying decoding or shape error.
	Err error
}

// Error implements error.
func (e *DecodeError) Error() string {
	return "loki: decode response: " + e.Err.Error()
}

// Unwrap returns the underlying error.
func (e *DecodeError) Unwrap() error {
	return e.Err
}
