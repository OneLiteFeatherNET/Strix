package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/stats"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// updateGolden rewrites the golden files from the current output. Run it once, then check the diff
// by hand against the contract before committing: go test ./internal/api -run EndToEnd -update
var updateGolden = flag.Bool("update", false, "rewrite the golden files in testdata/golden")

// fixedStatistics is the statistics document that the end-to-end fake builder returns.
func fixedStatistics() stats.Document {
	return stats.Document{
		GeneratedAt: "2026-12-05T12:00:00Z",
		Range:       "7d",
		Totals: stats.Totals{
			Handshakes: 1234, StatusPings: 1000, LoginAttempts: 150, Commands: 40,
			ChatMessages: 20, Payloads: 3, UniqueSources: ptr(int64(321)),
		},
		Series: stats.Series{Step: "6h", Points: []stats.Point{
			{T: "2026-11-28T12:00:00Z", StatusPings: 10, Logins: 2},
			{T: "2026-11-28T18:00:00Z", StatusPings: 12, Logins: 0},
		}},
		TopCountries:     []stats.Entry{{Key: "US", Count: 500}, {Key: "DE", Count: 300}},
		TopClientBrands:  []stats.Entry{{Key: "vanilla", Count: 400}},
		TopCommands:      []stats.Entry{{Key: "login", Count: 30}},
		ProtocolVersions: []stats.Entry{{Key: "774", Count: 900}},
		PayloadKinds:     []stats.Entry{{Key: "jndi", Count: 3}},
	}
}

// seedEndToEnd stores three bots: one with two sessions and a login, one with a status ping and
// no disconnect, and one without geo data that reached the payload stage.
func seedEndToEnd(t *testing.T, h *harness) {
	t.Helper()
	germany := &store.Geo{ASN: ptr(int32(64500)), ASOrg: ptr("Example Hosting"), Country: ptr("DE")}
	seed(t, h.mem,
		fixtureSession{
			n: 1, ip: "203.0.113.7", started: minutesBefore(12), stage: store.StageLogin,
			username: ptr("steve"), brand: ptr("vanilla"), server: ptr("play.example.net"),
			protocol: ptr("774"), intent: ptr("login"),
			ended: ptr(minutesBefore(12).Add(4120 * time.Millisecond)), duration: ptr(int32(4120)),
			geo: germany,
			events: []fixtureEvent{
				{at: minutesBefore(12), kind: "handshake"},
				// The store holds the text of a login; the API must not return it.
				{at: minutesBefore(12).Add(time.Second), kind: "login", command: ptr("login"), text: ptr("hunter2")},
				{at: minutesBefore(12).Add(4120 * time.Millisecond), kind: "disconnect"},
			},
		},
		fixtureSession{
			n: 2, ip: "203.0.113.7", started: minutesBefore(3), stage: store.StageChatOrCommand,
			username: ptr("alex"), brand: ptr("vanilla"), server: ptr("play.example.net"),
			protocol: ptr("774"), intent: ptr("login"), geo: germany,
			events: []fixtureEvent{
				{at: minutesBefore(3), kind: "handshake"},
				{at: minutesBefore(3).Add(2 * time.Second), kind: "chat", text: ptr("hello <b>there</b>")},
			},
		},
		fixtureSession{
			n: 3, ip: "198.51.100.9", started: minutesBefore(7), stage: store.StagePing,
			protocol: ptr("774"), intent: ptr("status"), server: ptr("play.example.net"),
			geo:    &store.Geo{ASN: ptr(int32(64501)), ASOrg: ptr("Example Transit"), Country: ptr("US")},
			events: []fixtureEvent{{at: minutesBefore(7), kind: "handshake"}},
		},
		fixtureSession{
			n: 4, ip: "192.0.2.44", started: minutesBefore(20), stage: store.StagePayload,
			events: []fixtureEvent{
				{at: minutesBefore(20), kind: "handshake"},
				{at: minutesBefore(20).Add(time.Second), kind: "payload", payloadKind: ptr("jndi"), payloadSource: ptr("chat")},
			},
		},
	)
}

// fetch returns the status and body of a GET on url, through a real HTTP server.
func fetch(t *testing.T, url string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return resp.StatusCode, body
}

// indent returns body pretty-printed with a trailing newline, the form of the golden files.
func indent(t *testing.T, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Indent(&buf, body, "", "  "); err != nil {
		t.Fatalf("body is not JSON: %v; body = %s", err, body)
	}
	buf.WriteByte('\n')
	return buf.Bytes()
}

func TestEndToEndMatchesGoldenFiles(t *testing.T) {
	h := newHarness(t)
	h.stats.fn = func(context.Context, stats.RangeSpec) (stats.Document, error) {
		return fixedStatistics(), nil
	}
	seedEndToEnd(t, h)
	srv := httptest.NewServer(h.h)
	defer srv.Close()

	cases := map[string]string{
		"stats-7d":        "/v1/stats?range=7d",
		"bots":            "/v1/bots",
		"bot-203.0.113.7": "/v1/bots/203.0.113.7",
		"activity":        "/v1/activity",
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			status, body := fetch(t, srv.URL+target)
			if status != 200 {
				t.Fatalf("GET %s status = %d, body = %s", target, status, body)
			}
			got := indent(t, body)
			path := filepath.Join("testdata", "golden", name+".json")

			if *updateGolden {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatalf("create golden directory: %v", err)
				}
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatalf("write golden file: %v", err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden file %s: %v", path, err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("response differs from %s\n--- got\n%s--- want\n%s", path, got, want)
			}
		})
	}
}
