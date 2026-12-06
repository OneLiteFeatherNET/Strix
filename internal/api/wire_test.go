package api_test

import (
	"encoding/json"
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/stats"
)

// The types below decode the responses of the bot endpoints. They are written out here, from the
// contract, and not taken from the production package, so that a test checks the JSON and not the
// code that produces it.

// botJSON is one bot as the list and the detail show it.
type botJSON struct {
	IP        string   `json:"ip"`
	ASN       *int     `json:"asn"`
	ASOrg     *string  `json:"asOrg"`
	Country   *string  `json:"country"`
	FirstSeen string   `json:"firstSeen"`
	LastSeen  string   `json:"lastSeen"`
	Sessions  int      `json:"sessions"`
	MaxStage  *string  `json:"maxStage"`
	LastBrand *string  `json:"lastBrand"`
	Usernames []string `json:"usernames"`

	RateLimited       bool    `json:"rateLimited"`
	RateLimitedSince  *string `json:"rateLimitedSince"`
	RateLimitedUntil  *string `json:"rateLimitedUntil"`
	RateLimitOffenses int     `json:"rateLimitOffenses"`
	BytesIn           *int64  `json:"bytesIn"`
	BytesOut          *int64  `json:"bytesOut"`
}

// botListBody is the response of GET /v1/bots.
type botListBody struct {
	GeneratedAt string    `json:"generatedAt"`
	Items       []botJSON `json:"items"`
	NextCursor  *string   `json:"nextCursor"`
}

// botDetailBody is the response of GET /v1/bots/{ip}.
type botDetailBody struct {
	GeneratedAt    string        `json:"generatedAt"`
	RecentSessions []sessionJSON `json:"recentSessions"`
	botJSON
}

// sessionJSON is one session item of a bot detail.
type sessionJSON struct {
	SessionID       string      `json:"sessionId"`
	StartedAt       string      `json:"startedAt"`
	EndedAt         *string     `json:"endedAt"`
	DurationMs      *int        `json:"durationMs"`
	ProtocolVersion *string     `json:"protocolVersion"`
	Intent          *string     `json:"intent"`
	ServerAddress   *string     `json:"serverAddress"`
	Username        *string     `json:"username"`
	Brand           *string     `json:"brand"`
	ClientUUID      *string     `json:"clientUuid"`
	ClientUUIDKind  *string     `json:"clientUuidKind"`
	Stage           *string     `json:"stage"`
	BytesIn         *int64      `json:"bytesIn"`
	BytesOut        *int64      `json:"bytesOut"`
	Events          []eventJSON `json:"events"`
}

// eventJSON is one event of a session item.
type eventJSON struct {
	T             string  `json:"t"`
	Event         string  `json:"event"`
	Command       *string `json:"command"`
	Text          *string `json:"text"`
	PayloadKind   *string `json:"payloadKind"`
	PayloadSource *string `json:"payloadSource"`
}

// activityItemJSON is one item of GET /v1/activity.
type activityItemJSON struct {
	SessionID       string  `json:"sessionId"`
	StartedAt       string  `json:"startedAt"`
	EndedAt         *string `json:"endedAt"`
	DurationMs      *int    `json:"durationMs"`
	ProtocolVersion *string `json:"protocolVersion"`
	Intent          *string `json:"intent"`
	ServerAddress   *string `json:"serverAddress"`
	Username        *string `json:"username"`
	Brand           *string `json:"brand"`
	ClientUUID      *string `json:"clientUuid"`
	ClientUUIDKind  *string `json:"clientUuidKind"`
	Stage           *string `json:"stage"`
	IP              string  `json:"ip"`
	Country         *string `json:"country"`
	ASN             *int    `json:"asn"`
	ASOrg           *string `json:"asOrg"`
}

// activityBody is the response of GET /v1/activity.
type activityBody struct {
	GeneratedAt string             `json:"generatedAt"`
	Items       []activityItemJSON `json:"items"`
}

// decodeBotList decodes the body of rec as a bot list.
func decodeBotList(t *testing.T, body []byte) botListBody {
	t.Helper()
	var out botListBody
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("bot list body is not valid: %v; body = %s", err, body)
	}
	return out
}

// decodeBotDetail decodes the body of a bot detail.
func decodeBotDetail(t *testing.T, body []byte) botDetailBody {
	t.Helper()
	var out botDetailBody
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("bot detail body is not valid: %v; body = %s", err, body)
	}
	return out
}

// decodeActivity decodes the body of an activity feed.
func decodeActivity(t *testing.T, body []byte) activityBody {
	t.Helper()
	var out activityBody
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("activity body is not valid: %v; body = %s", err, body)
	}
	return out
}

// decodeDocument decodes the body of a statistics response.
func decodeDocument(t *testing.T, body []byte) stats.Document {
	t.Helper()
	var out stats.Document
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("statistics body is not valid: %v; body = %s", err, body)
	}
	return out
}

// ipsOf returns the addresses of the bot list items in order.
func ipsOf(items []botJSON) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.IP)
	}
	return out
}

// sessionIDsOf returns the session identifiers in order.
func sessionIDsOf(sessions []sessionJSON) []string {
	out := make([]string, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, s.SessionID)
	}
	return out
}

// activitySessionIDs returns the session identifiers of the activity items in order.
func activitySessionIDs(items []activityItemJSON) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.SessionID)
	}
	return out
}
