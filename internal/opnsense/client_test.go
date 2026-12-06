package opnsense

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const testSecret = "s3cret-value-that-must-not-leak"

// recorded is one request that the fake server received.
type recorded struct {
	Method, Path, RawQuery, Auth, ContentType, Accept, Body string
}

// fakeAPI is an httptest server that imitates the alias utility. It records every request.
type fakeAPI struct {
	mu       sync.Mutex
	reqs     []recorded
	status   int    // HTTP status of every answer; zero means 200
	body     string // body of every answer
	listBody string // body of list answers when set
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, recorded{
		Method:      r.Method,
		Path:        r.URL.Path,
		RawQuery:    r.URL.RawQuery,
		Auth:        r.Header.Get("Authorization"),
		ContentType: r.Header.Get("Content-Type"),
		Accept:      r.Header.Get("Accept"),
		Body:        string(raw),
	})
	status, body := f.status, f.body
	if strings.HasPrefix(r.URL.Path, "/api/firewall/alias_util/list/") && f.listBody != "" {
		body = f.listBody
	}
	f.mu.Unlock()
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (f *fakeAPI) requests() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.reqs...)
}

// newPlainServer starts an HTTP server without TLS and returns it with a client config for it.
func newPlainServer(t *testing.T, api *fakeAPI) Config {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return Config{BaseURL: base, Alias: "lanius_abuse", APIKey: "key-id", APISecret: testSecret}
}

// pki is a CA and a server certificate for 127.0.0.1, generated in memory.
type pki struct {
	caPEM   []byte
	tlsCert tls.Certificate
}

func newPKI(t *testing.T) pki {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "fw01"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pki{
		caPEM:   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		tlsCert: tls.Certificate{Certificate: [][]byte{srvDER}, PrivateKey: srvKey},
	}
}

// newTLSServer starts an HTTPS server with the certificate of p.
func newTLSServer(t *testing.T, api *fakeAPI, p pki) *url.URL {
	t.Helper()
	srv := httptest.NewUnstartedServer(api)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{p.tlsCert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return base
}

func mustNew(t *testing.T, cfg Config) *Client {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestListAliasSendsGetWithRowCountAllAndBasicAuth(t *testing.T) {
	api := &fakeAPI{body: `{"total":0,"rowCount":0,"current":1,"rows":[]}`}
	c := mustNew(t, newPlainServer(t, api))

	if _, err := c.ListAlias(context.Background()); err != nil {
		t.Fatalf("ListAlias: %v", err)
	}
	reqs := api.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	r := reqs[0]
	if r.Method != http.MethodGet || r.Path != "/api/firewall/alias_util/list/lanius_abuse" {
		t.Errorf("request = %s %s, want GET list of lanius_abuse", r.Method, r.Path)
	}
	if r.RawQuery != "rowCount=-1" {
		t.Errorf("query = %q, want rowCount=-1", r.RawQuery)
	}
	if !strings.HasPrefix(r.Auth, "Basic ") {
		t.Errorf("Authorization = %q, want Basic authentication", r.Auth)
	}
	if r.Accept != "application/json" {
		t.Errorf("Accept = %q, want application/json", r.Accept)
	}
}

func TestListAliasReturnsEveryHostAddress(t *testing.T) {
	api := &fakeAPI{body: `{"total":2,"rowCount":2,"current":1,"rows":[{"ip":"203.0.113.7"},{"ip":"2001:db8::9"}]}`}
	c := mustNew(t, newPlainServer(t, api))

	got, err := c.ListAlias(context.Background())
	if err != nil {
		t.Fatalf("ListAlias: %v", err)
	}
	want := []netip.Addr{netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("2001:db8::9")}
	if len(got.Addresses) != len(want) || got.Addresses[0] != want[0] || got.Addresses[1] != want[1] {
		t.Errorf("Addresses = %v, want %v", got.Addresses, want)
	}
	if got.Skipped != 0 {
		t.Errorf("Skipped = %d, want 0", got.Skipped)
	}
}

func TestListAliasSkipsNetworksAndCountsThem(t *testing.T) {
	api := &fakeAPI{body: `{"total":2,"rowCount":2,"current":1,"rows":[{"ip":"203.0.113.0/24"},{"ip":"198.51.100.9"}]}`}
	c := mustNew(t, newPlainServer(t, api))

	got, err := c.ListAlias(context.Background())
	if err != nil {
		t.Fatalf("a network entry must not be an error: %v", err)
	}
	if len(got.Addresses) != 1 || got.Addresses[0] != netip.MustParseAddr("198.51.100.9") {
		t.Errorf("Addresses = %v, want only 198.51.100.9", got.Addresses)
	}
	if got.Skipped != 1 {
		t.Errorf("Skipped = %d, want 1", got.Skipped)
	}
}

func TestListAliasEmptyRowsIsAnEmptyTable(t *testing.T) {
	api := &fakeAPI{body: `{"total":0,"rowCount":0,"current":1,"rows":[]}`}
	c := mustNew(t, newPlainServer(t, api))

	got, err := c.ListAlias(context.Background())
	if err != nil {
		t.Fatalf("empty rows must be a successful empty table: %v", err)
	}
	if len(got.Addresses) != 0 {
		t.Errorf("Addresses = %v, want none", got.Addresses)
	}
}

func TestListAliasHTTPErrorNamesAliasAndStatusOnly(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		api := &fakeAPI{status: status, body: `{}`}
		cfg := newPlainServer(t, api)
		c := mustNew(t, cfg)

		_, err := c.ListAlias(context.Background())
		if err == nil {
			t.Fatalf("status %d: ListAlias succeeded, want error", status)
		}
		msg := err.Error()
		if !strings.Contains(msg, "lanius_abuse") || !strings.Contains(msg, http.StatusText(status)) && !strings.Contains(msg, strconv.Itoa(status)) {
			t.Errorf("status %d: error %q does not name the alias and the status", status, msg)
		}
		assertNoSecret(t, msg, cfg.BaseURL.String())
	}
}

func TestListAliasRejectsBodyThatIsNotJSON(t *testing.T) {
	api := &fakeAPI{body: `<html>login</html>`}
	c := mustNew(t, newPlainServer(t, api))

	if _, err := c.ListAlias(context.Background()); err == nil {
		t.Fatal("non-JSON body: ListAlias succeeded, want error")
	}
}

func TestListAliasRejectsBodyWithoutRows(t *testing.T) {
	api := &fakeAPI{body: `{"total":0,"rowCount":0,"current":1}`}
	c := mustNew(t, newPlainServer(t, api))

	if _, err := c.ListAlias(context.Background()); err == nil {
		t.Fatal("body without rows: ListAlias succeeded, want error")
	}
}

func TestAddAddressSendsFormEncodedPostWithAddress(t *testing.T) {
	api := &fakeAPI{body: `{"status":"done"}`}
	c := mustNew(t, newPlainServer(t, api))

	if err := c.AddAddress(context.Background(), "203.0.113.7"); err != nil {
		t.Fatalf("AddAddress: %v", err)
	}
	r := api.requests()[0]
	if r.Method != http.MethodPost || r.Path != "/api/firewall/alias_util/add/lanius_abuse" {
		t.Errorf("request = %s %s, want POST add of lanius_abuse", r.Method, r.Path)
	}
	if r.Body != "address=203.0.113.7" {
		t.Errorf("body = %q, want form field address", r.Body)
	}
	if r.ContentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q, want form encoding", r.ContentType)
	}
	if !strings.HasPrefix(r.Auth, "Basic ") {
		t.Errorf("Authorization = %q, want Basic authentication", r.Auth)
	}
}

func TestRemoveAddressSendsFormEncodedPostWithAddress(t *testing.T) {
	api := &fakeAPI{body: `{"status":"done"}`}
	c := mustNew(t, newPlainServer(t, api))

	if err := c.RemoveAddress(context.Background(), "203.0.113.7"); err != nil {
		t.Fatalf("RemoveAddress: %v", err)
	}
	r := api.requests()[0]
	if r.Method != http.MethodPost || r.Path != "/api/firewall/alias_util/delete/lanius_abuse" {
		t.Errorf("request = %s %s, want POST delete of lanius_abuse", r.Method, r.Path)
	}
	if r.Body != "address=203.0.113.7" {
		t.Errorf("body = %q, want form field address", r.Body)
	}
}

func TestAddAndRemoveSucceedOnlyForStatusDone(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"status failed", `{"status":"failed"}`},
		{"status missing", `{}`},
		{"other status", `{"status":"ok"}`},
	}
	for _, tc := range cases {
		t.Run("add "+tc.name, func(t *testing.T) {
			c := mustNew(t, newPlainServer(t, &fakeAPI{body: tc.body}))
			if err := c.AddAddress(context.Background(), "203.0.113.7"); err == nil {
				t.Errorf("AddAddress with %s: succeeded, want error", tc.body)
			}
		})
		t.Run("remove "+tc.name, func(t *testing.T) {
			c := mustNew(t, newPlainServer(t, &fakeAPI{body: tc.body}))
			if err := c.RemoveAddress(context.Background(), "203.0.113.7"); err == nil {
				t.Errorf("RemoveAddress with %s: succeeded, want error", tc.body)
			}
		})
	}
}

func TestAddAndRemoveFailOnHTTPErrorWithoutSendingSecret(t *testing.T) {
	cfg := newPlainServer(t, &fakeAPI{status: http.StatusInternalServerError, body: `{}`})
	c := mustNew(t, cfg)

	for name, call := range map[string]func() error{
		"add":    func() error { return c.AddAddress(context.Background(), "203.0.113.7") },
		"remove": func() error { return c.RemoveAddress(context.Background(), "203.0.113.7") },
	} {
		err := call()
		if err == nil {
			t.Fatalf("%s: succeeded on HTTP 500", name)
		}
		assertNoSecret(t, err.Error(), cfg.BaseURL.String())
	}
}

func TestAddAndRemoveRejectValuesThatAreNotHostAddresses(t *testing.T) {
	for _, raw := range []string{"203.0.113.0/24", "example.com", "", "203.0.113.7/32", "not-an-ip"} {
		api := &fakeAPI{body: `{"status":"done"}`}
		c := mustNew(t, newPlainServer(t, api))

		if err := c.AddAddress(context.Background(), raw); err == nil {
			t.Errorf("AddAddress(%q): succeeded, want error", raw)
		}
		if err := c.RemoveAddress(context.Background(), raw); err == nil {
			t.Errorf("RemoveAddress(%q): succeeded, want error", raw)
		}
		if n := len(api.requests()); n != 0 {
			t.Errorf("AddAddress/RemoveAddress(%q) sent %d requests, want none", raw, n)
		}
	}
}

func TestCallsWithExpiredContextSendNoRequest(t *testing.T) {
	api := &fakeAPI{body: `{"status":"done","rows":[]}`}
	c := mustNew(t, newPlainServer(t, api))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := c.ListAlias(ctx); err == nil {
		t.Error("ListAlias with a done context succeeded")
	}
	if err := c.AddAddress(ctx, "203.0.113.7"); err == nil {
		t.Error("AddAddress with a done context succeeded")
	}
	if err := c.RemoveAddress(ctx, "203.0.113.7"); err == nil {
		t.Error("RemoveAddress with a done context succeeded")
	}
	if n := len(api.requests()); n != 0 {
		t.Errorf("requests = %d, want none", n)
	}
}

func TestTLSVerificationUsesCAFile(t *testing.T) {
	p := newPKI(t)
	api := &fakeAPI{body: `{"total":0,"rowCount":0,"current":1,"rows":[]}`}
	base := newTLSServer(t, api, p)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, p.caPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	c := mustNew(t, Config{BaseURL: base, Alias: "lanius_abuse", APIKey: "k", APISecret: testSecret, CAFile: caFile})
	if _, err := c.ListAlias(context.Background()); err != nil {
		t.Errorf("with the CA file the certificate must be trusted: %v", err)
	}
}

func TestTLSVerificationRejectsUnknownCAWithoutCAFile(t *testing.T) {
	p := newPKI(t)
	base := newTLSServer(t, &fakeAPI{body: `{"rows":[]}`}, p)

	c := mustNew(t, Config{BaseURL: base, Alias: "lanius_abuse", APIKey: "k", APISecret: testSecret})
	if _, err := c.ListAlias(context.Background()); err == nil {
		t.Error("without a CA file an unknown certificate was accepted")
	}
}

func TestTLSVerificationSkippedOnlyWhenInsecureIsSet(t *testing.T) {
	p := newPKI(t)
	base := newTLSServer(t, &fakeAPI{body: `{"rows":[]}`}, p)

	c := mustNew(t, Config{BaseURL: base, Alias: "lanius_abuse", APIKey: "k", APISecret: testSecret, InsecureSkipVerify: true})
	if _, err := c.ListAlias(context.Background()); err != nil {
		t.Errorf("with insecure verification the certificate must be accepted: %v", err)
	}
}

func TestNewRejectsMissingCAFile(t *testing.T) {
	base, _ := url.Parse("https://127.0.0.1:1")
	_, err := New(Config{BaseURL: base, Alias: "lanius_abuse", APIKey: "k", APISecret: testSecret,
		CAFile: filepath.Join(t.TempDir(), "missing.pem")})
	if err == nil {
		t.Fatal("New with a missing CA file succeeded")
	}
	if strings.Contains(err.Error(), "missing.pem") {
		t.Errorf("error %q echoes the file path", err)
	}
}

func TestClientHasOnlyTheListAddAndDeletePaths(t *testing.T) {
	api := &fakeAPI{body: `{"status":"done","rows":[]}`}
	c := mustNew(t, newPlainServer(t, api))
	ctx := context.Background()

	// A full cycle with a re-add: list, add, delete. The fake answers every call with status done.
	api.listBody = `{"total":1,"rowCount":1,"current":1,"rows":[{"ip":"203.0.113.7"}]}`
	if _, err := c.ListAlias(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.AddAddress(ctx, "203.0.113.7"); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveAddress(ctx, "203.0.113.7"); err != nil {
		t.Fatal(err)
	}
	for _, r := range api.requests() {
		if strings.Contains(r.Path, "/flush/") {
			t.Errorf("flush was called: %s", r.Path)
		}
		if !strings.HasPrefix(r.Path, "/api/firewall/alias_util/list/") &&
			!strings.HasPrefix(r.Path, "/api/firewall/alias_util/add/") &&
			!strings.HasPrefix(r.Path, "/api/firewall/alias_util/delete/") {
			t.Errorf("unexpected path %s", r.Path)
		}
	}
}

// assertNoSecret fails when msg contains the API secret or the base URL.
func assertNoSecret(t *testing.T, msg, baseURL string) {
	t.Helper()
	if strings.Contains(msg, testSecret) {
		t.Errorf("error %q contains the API secret", msg)
	}
	if baseURL != "" && strings.Contains(msg, baseURL) {
		t.Errorf("error %q contains the base URL", msg)
	}
}
