package api

import (
	"strings"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// maxListedUsernames is the number of usernames a bot shows, most recent first.
const maxListedUsernames = 5

// botItem is one bot. The bot list and the bot detail share it: the detail embeds it.
type botItem struct {
	IP        string   `json:"ip"`
	ASN       *int32   `json:"asn"`
	ASOrg     *string  `json:"asOrg"`
	Country   *string  `json:"country"`
	FirstSeen string   `json:"firstSeen"`
	LastSeen  string   `json:"lastSeen"`
	Sessions  int      `json:"sessions"`
	MaxStage  *string  `json:"maxStage"`
	LastBrand *string  `json:"lastBrand"`
	Usernames []string `json:"usernames"`
	// RateLimited is true while the bot's address has an open offense whose ban has not expired.
	RateLimited bool `json:"rateLimited"`
	// RateLimitedSince and RateLimitedUntil are the detection and the end of that ban, or null.
	RateLimitedSince *string `json:"rateLimitedSince"`
	RateLimitedUntil *string `json:"rateLimitedUntil"`
	// RateLimitOffenses counts the offenses of the address inside the lookback window.
	RateLimitOffenses int `json:"rateLimitOffenses"`
	// BytesIn and BytesOut are the payload bytes of the bot's retained sessions, or null.
	BytesIn  *int64 `json:"bytesIn"`
	BytesOut *int64 `json:"bytesOut"`
	// Lat and Lon are the approximate location of the bot in degrees, rounded to one decimal place,
	// or null together. They are null when the database has no entry or the lookup is disabled.
	Lat *float64 `json:"lat"`
	Lon *float64 `json:"lon"`
}

// botListBody is the response of GET /v1/bots.
type botListBody struct {
	GeneratedAt string    `json:"generatedAt"`
	Items       []botItem `json:"items"`
	NextCursor  *string   `json:"nextCursor"`
}

// botDetailBody is the response of GET /v1/bots/{ip}: the bot and its recent sessions.
type botDetailBody struct {
	GeneratedAt string `json:"generatedAt"`
	botItem
	RecentSessions []sessionItem `json:"recentSessions"`
}

// groupItem is one group of GET /v1/groups. The network fields are filled for their grouping only.
type groupItem struct {
	Key             string  `json:"key"`
	ASN             *int32  `json:"asn"`
	ASOrg           *string `json:"asOrg"`
	Country         *string `json:"country"`
	ProtocolVersion *int32  `json:"protocolVersion"`
	Bots            int     `json:"bots"`
	Sessions        int     `json:"sessions"`
	FirstSeen       string  `json:"firstSeen"`
	LastSeen        string  `json:"lastSeen"`
	MaxStage        *string `json:"maxStage"`
}

// groupsBody is the response of GET /v1/groups. It has no cursor: the list is bounded by limit.
type groupsBody struct {
	GeneratedAt string      `json:"generatedAt"`
	By          string      `json:"by"`
	Items       []groupItem `json:"items"`
}

// sessionFields are the keys that a session item and an activity item share.
type sessionFields struct {
	SessionID       string  `json:"sessionId"`
	StartedAt       string  `json:"startedAt"`
	EndedAt         *string `json:"endedAt"`
	DurationMs      *int32  `json:"durationMs"`
	ProtocolVersion *string `json:"protocolVersion"`
	Intent          *string `json:"intent"`
	ServerAddress   *string `json:"serverAddress"`
	Username        *string `json:"username"`
	Brand           *string `json:"brand"`
	ClientUUID      *string `json:"clientUuid"`
	ClientUUIDKind  *string `json:"clientUuidKind"`
	Stage           *string `json:"stage"`
	// BytesIn and BytesOut are the payload bytes of the session, or null.
	BytesIn  *int64 `json:"bytesIn"`
	BytesOut *int64 `json:"bytesOut"`
}

// sessionItem is one session of a bot detail, with its events in time order.
type sessionItem struct {
	sessionFields
	Events []eventItem `json:"events"`
}

// eventItem is one event of a session.
type eventItem struct {
	T             string  `json:"t"`
	Event         string  `json:"event"`
	Command       *string `json:"command"`
	Text          *string `json:"text"`
	PayloadKind   *string `json:"payloadKind"`
	PayloadSource *string `json:"payloadSource"`
}

// activityItem is one session of the activity feed, with the bot it belongs to.
type activityItem struct {
	sessionFields
	IP      string   `json:"ip"`
	Country *string  `json:"country"`
	ASN     *int32   `json:"asn"`
	ASOrg   *string  `json:"asOrg"`
	Lat     *float64 `json:"lat"`
	Lon     *float64 `json:"lon"`
}

// activityBody is the response of GET /v1/activity.
type activityBody struct {
	GeneratedAt string         `json:"generatedAt"`
	Items       []activityItem `json:"items"`
}

// newBotItem maps a stored bot to its API form. At most five usernames are shown.
func newBotItem(b store.BotRow) botItem {
	return botItem{
		IP:        b.IP.String(),
		ASN:       b.ASN,
		ASOrg:     b.ASOrg,
		Country:   b.Country,
		FirstSeen: formatTime(b.FirstSeen),
		LastSeen:  formatTime(b.LastSeen),
		Sessions:  b.Sessions,
		MaxStage:  stageName(b.MaxStage),
		LastBrand: b.LastBrand,
		Usernames: firstStrings(b.Usernames, maxListedUsernames),

		RateLimited:       b.ActiveBan != nil,
		RateLimitedSince:  formatTimePtrOf(b.ActiveBan, func(a *store.ActiveBan) time.Time { return a.DetectedAt }),
		RateLimitedUntil:  formatTimePtrOf(b.ActiveBan, func(a *store.ActiveBan) time.Time { return a.BanUntil }),
		RateLimitOffenses: b.Offenses,
		BytesIn:           b.BytesIn,
		BytesOut:          b.BytesOut,
		Lat:               latOf(b.Coords),
		Lon:               lonOf(b.Coords),
	}
}

// latOf returns the latitude of c, or nil.
func latOf(c *store.Coordinates) *float64 {
	if c == nil {
		return nil
	}
	return &c.Lat
}

// lonOf returns the longitude of c, or nil.
func lonOf(c *store.Coordinates) *float64 {
	if c == nil {
		return nil
	}
	return &c.Lon
}

// formatTimePtrOf formats one field of an active ban, or returns null without a ban.
func formatTimePtrOf(ban *store.ActiveBan, field func(*store.ActiveBan) time.Time) *string {
	if ban == nil {
		return nil
	}
	s := formatTime(field(ban))
	return &s
}

// newGroupItem maps one group row to its API form.
func newGroupItem(g store.GroupRow) groupItem {
	return groupItem{
		Key:             g.Key,
		ASN:             g.ASN,
		ASOrg:           g.ASOrg,
		Country:         g.Country,
		ProtocolVersion: g.ProtocolVersion,
		Bots:            g.Bots,
		Sessions:        g.Sessions,
		FirstSeen:       formatTime(g.FirstSeen),
		LastSeen:        formatTime(g.LastSeen),
		MaxStage:        stageName(g.MaxStage),
	}
}

// newSessionFields maps the session values that a session item and an activity item share.
func newSessionFields(v store.SessionView) sessionFields {
	return sessionFields{
		SessionID:       v.SessionID,
		StartedAt:       formatTime(v.StartedAt),
		EndedAt:         formatTimePtr(v.EndedAt),
		DurationMs:      v.DurationMs,
		ProtocolVersion: v.ProtocolVersion,
		Intent:          v.Intent,
		ServerAddress:   v.ServerAddress,
		Username:        v.Username,
		Brand:           v.Brand,
		ClientUUID:      v.ClientUUIDPrefix,
		ClientUUIDKind:  v.ClientUUIDKind,
		Stage:           stageName(v.Stage),
		BytesIn:         v.BytesIn,
		BytesOut:        v.BytesOut,
	}
}

// newSessionItem maps a stored session with at most eventLimit events, in time order.
func newSessionItem(v store.SessionView) sessionItem {
	events := v.Events
	if len(events) > eventLimit {
		events = events[:eventLimit]
	}
	out := make([]eventItem, 0, len(events))
	for _, e := range events {
		out = append(out, newEventItem(e))
	}
	return sessionItem{sessionFields: newSessionFields(v), Events: out}
}

// newActivityItem maps one row of the activity feed.
func newActivityItem(r store.ActivityRow) activityItem {
	return activityItem{
		sessionFields: newSessionFields(r.Session),
		IP:            r.IP.String(),
		Country:       r.Country,
		ASN:           r.ASN,
		ASOrg:         r.ASOrg,
		Lat:           latOf(r.Coords),
		Lon:           lonOf(r.Coords),
	}
}

// newEventItem maps one stored event. The text of a password event is never returned: a login
// event, and a command whose name is a password command (bot-profiles spec, "Passwords are never
// stored"), return null text even when the store holds some.
func newEventItem(e store.EventView) eventItem {
	text := e.Text
	if isPasswordEvent(e.Kind, e.Command) {
		text = nil
	}
	return eventItem{
		T:             formatTime(e.Time),
		Event:         e.Kind,
		Command:       e.Command,
		Text:          text,
		PayloadKind:   e.PayloadKind,
		PayloadSource: e.PayloadSource,
	}
}

// isPasswordEvent reports whether an event may carry a password. The command name is compared the
// way the ingester normalises it: lower case, leading slash removed, first word.
func isPasswordEvent(kind string, command *string) bool {
	if kind == ingest.EventLogin {
		return true
	}
	if command == nil {
		return false
	}
	words := strings.Fields(strings.TrimPrefix(strings.ToLower(*command), "/"))
	return len(words) > 0 && ingest.PasswordCommands[words[0]]
}

// stageName returns the API name of a stage, or nil for StageNone, which is never published as an
// empty string.
func stageName(s store.Stage) *string {
	name := s.String()
	if name == "" {
		return nil
	}
	return &name
}

// firstStrings returns a copy of at most n entries of list. The result is never nil, so that an
// empty list is served as [] and not as null.
func firstStrings(list []string, n int) []string {
	if len(list) > n {
		list = list[:n]
	}
	out := make([]string, len(list))
	copy(out, list)
	return out
}
