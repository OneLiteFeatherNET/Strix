// Package opnsense is the client of the OPNsense alias utility that Strix uses to read and change the
// rate-limit table of the firewall. It makes three calls only, for one alias: list, add and delete.
// It never calls flush and never touches another alias (openspec track-rate-limit-and-traffic,
// design decision 5).
package opnsense

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

// defaultTimeout bounds one call when Config.Timeout is zero.
const defaultTimeout = 10 * time.Second

// maxBody bounds the size of one answer. The table holds a few hundred addresses at most.
const maxBody = 1 << 20

// Config is the connection of one client.
type Config struct {
	// BaseURL is the base URL of the firewall, for example https://10.200.2.1:443. Required.
	BaseURL *url.URL
	// Alias is the alias whose table the client changes, for example lanius_abuse. Required.
	Alias string
	// APIKey is the user name of the HTTP Basic authentication. Required.
	APIKey string
	// APISecret is the password of the HTTP Basic authentication. Required. Never logged.
	APISecret string
	// CAFile is a PEM file with the CA of the firewall certificate. Empty means the system roots.
	CAFile string
	// InsecureSkipVerify disables certificate verification. Only for a self-signed certificate that
	// has no CA file.
	InsecureSkipVerify bool
	// Timeout bounds one call. Zero means ten seconds.
	Timeout time.Duration
}

// Client calls the alias utility. It is safe for concurrent use.
type Client struct {
	base   *url.URL
	alias  string
	key    string
	secret string
	http   *http.Client
}

// Listing is the content of the alias at one poll.
type Listing struct {
	// Addresses are the single host addresses of the table, in the order of the firewall.
	Addresses []netip.Addr
	// Skipped counts the entries that are not single host addresses, such as networks.
	Skipped int
}

// Error describes a failed call. It names the action, the alias and the HTTP status or the reason.
// It never contains the URL, the key or the secret.
type Error struct {
	Action string
	Alias  string
	Status int    // HTTP status, zero when the request did not get an answer
	Reason string // fixed description of the failure
}

// Error returns the message of the failure.
func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("opnsense: %s %s: HTTP %d", e.Action, e.Alias, e.Status)
	}
	return fmt.Sprintf("opnsense: %s %s: %s", e.Action, e.Alias, e.Reason)
}

// New returns a client for cfg. It reads the CA file when one is set, and fails when the file is
// missing or holds no certificate. Its error never names the file.
func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == nil {
		return nil, errors.New("opnsense: base URL is required")
	}
	if cfg.Alias == "" || cfg.APIKey == "" || cfg.APISecret == "" {
		return nil, errors.New("opnsense: alias, key and secret are required")
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: cfg.InsecureSkipVerify} // opt-in by configuration only
	if cfg.CAFile != "" {
		pemData, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, errors.New("opnsense: CA file cannot be read")
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemData) {
			return nil, errors.New("opnsense: CA file holds no certificate")
		}
		tlsConfig.RootCAs = pool
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	transport := &http.Transport{
		TLSClientConfig:     tlsConfig,
		TLSHandshakeTimeout: timeout,
		DialContext:         (&net.Dialer{Timeout: timeout}).DialContext,
		MaxIdleConns:        1,
		IdleConnTimeout:     30 * time.Second,
	}
	return &Client{
		base:   cfg.BaseURL,
		alias:  cfg.Alias,
		key:    cfg.APIKey,
		secret: cfg.APISecret,
		http:   &http.Client{Transport: transport, Timeout: timeout},
	}, nil
}

// listRows is the answer of the list action. Rows is a pointer so that a missing array is detected.
type listRows struct {
	Rows *[]struct {
		IP string `json:"ip"`
	} `json:"rows"`
}

// ListAlias returns the content of the alias. An empty table is a successful empty listing.
func (c *Client) ListAlias(ctx context.Context) (Listing, error) {
	body, err := c.call(ctx, "list", http.MethodGet, "/api/firewall/alias_util/list/"+url.PathEscape(c.alias)+"?rowCount=-1", nil)
	if err != nil {
		return Listing{}, err
	}
	var answer listRows
	if err := json.Unmarshal(body, &answer); err != nil {
		return Listing{}, &Error{Action: "list", Alias: c.alias, Reason: "answer is not JSON"}
	}
	if answer.Rows == nil {
		return Listing{}, &Error{Action: "list", Alias: c.alias, Reason: "answer has no rows"}
	}
	var out Listing
	for _, row := range *answer.Rows {
		addr, err := netip.ParseAddr(row.IP)
		if err != nil {
			out.Skipped++
			continue
		}
		out.Addresses = append(out.Addresses, addr)
	}
	return out, nil
}

// AddAddress adds one host address to the alias. It succeeds only when the firewall answers status done.
func (c *Client) AddAddress(ctx context.Context, address string) error {
	return c.change(ctx, "add", address)
}

// RemoveAddress removes one host address from the alias. It succeeds only when the firewall answers
// status done.
func (c *Client) RemoveAddress(ctx context.Context, address string) error {
	return c.change(ctx, "delete", address)
}

// change runs the add or delete action for one address. The address is validated before a request
// is made: the firewall does not check it.
func (c *Client) change(ctx context.Context, action, address string) error {
	addr, err := parseHostAddress(address)
	if err != nil {
		return &Error{Action: action, Alias: c.alias, Reason: "value is not a host address"}
	}
	form := url.Values{"address": {addr.String()}}
	body, err := c.call(ctx, action, http.MethodPost, "/api/firewall/alias_util/"+action+"/"+url.PathEscape(c.alias), form)
	if err != nil {
		return err
	}
	var answer struct {
		Status *string `json:"status"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.Status == nil {
		return &Error{Action: action, Alias: c.alias, Reason: "answer has no status"}
	}
	if *answer.Status != "done" {
		return &Error{Action: action, Alias: c.alias, Reason: "status is not done"}
	}
	return nil
}

// parseHostAddress accepts a single IP address and rejects networks, names and empty values.
func parseHostAddress(raw string) (netip.Addr, error) {
	if raw == "" || strings.Contains(raw, "/") {
		return netip.Addr{}, errors.New("not a host address")
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}, err
	}
	return addr, nil
}

// call sends one request with Basic authentication and returns the body of a 200 answer.
func (c *Client) call(ctx context.Context, action, method, path string, form url.Values) ([]byte, error) {
	endpoint := *c.base
	rawPath, rawQuery, _ := strings.Cut(path, "?")
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/") + rawPath
	endpoint.RawPath = ""
	endpoint.RawQuery = rawQuery
	fail := func(reason string) error { return &Error{Action: action, Alias: c.alias, Reason: reason} }

	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), reader)
	if err != nil {
		return nil, fail("request cannot be built")
	}
	req.SetBasicAuth(c.key, c.secret)
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fail("request failed")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fail("answer could not be read")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &Error{Action: action, Alias: c.alias, Status: resp.StatusCode}
	}
	return body, nil
}
