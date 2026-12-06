// Package store defines the durable data model of Strix and the operations the rest of the service
// needs. Implementations: storetest (in memory, for unit tests) and postgres (pgx/v5).
//
// Every implementation must satisfy the same contract; see storetest.RunContract.
package store

import (
	"context"
	"net/netip"
	"time"
)

// CursorName is documentation of the single ingestion position: the Loki lanius stream.
const CursorName = "loki-lanius"

// RetentionWindow is the fixed retention of events, sessions and bot profiles (bot-profiles spec).
// It is deliberately not configurable.
const RetentionWindow = 365 * 24 * time.Hour

// Stage is the furthest step a session reached. The values are stored as smallint.
type Stage int16

// Stages in increasing order.
const (
	StageNone          Stage = 0 // no stage known; never stored for a session
	StagePing          Stage = 1
	StageLogin         Stage = 2
	StageChatOrCommand Stage = 3
	StagePayload       Stage = 4
)

// String returns the API name of the stage: ping, login, chat_or_command or payload.
func (s Stage) String() string {
	switch s {
	case StagePing:
		return "ping"
	case StageLogin:
		return "login"
	case StageChatOrCommand:
		return "chat_or_command"
	case StagePayload:
		return "payload"
	default:
		return ""
	}
}

// ParseStage maps an API name to a stage. It reports false for unknown names.
func ParseStage(name string) (Stage, bool) {
	switch name {
	case "ping":
		return StagePing, true
	case "login":
		return StageLogin, true
	case "chat_or_command":
		return StageChatOrCommand, true
	case "payload":
		return StagePayload, true
	default:
		return StageNone, false
	}
}

// SortKey is the ordering of the bot list.
type SortKey string

// Sort keys accepted by the bot list.
const (
	SortLastSeen  SortKey = "last_seen"
	SortFirstSeen SortKey = "first_seen"
	SortSessions  SortKey = "sessions"
)

// Event is one Lanius event ready to be stored. Nullable columns are pointers, so that an empty
// string and an absent value stay distinct.
type Event struct {
	DedupKey      []byte
	SessionID     string // canonical lowercase UUID
	IP            netip.Addr
	Time          time.Time
	Kind          string // handshake, login, client_brand, chat, command, payload or disconnect
	Command       *string
	Text          *string // already truncated and cleaned by the ingester
	PayloadKind   *string
	PayloadSource *string
}

// SessionUpdate carries the session-level data seen in one batch. The store merges it into the
// stored session: the start is the earliest time, the stage only moves forward, and the other
// values are replaced when the update has one.
type SessionUpdate struct {
	SessionID       string // canonical lowercase UUID
	IP              netip.Addr
	StartedAt       time.Time
	EndedAt         *time.Time
	DurationMs      *int32
	ProtocolVersion *string
	Intent          *string
	ServerAddress   *string
	Username        *string
	Brand           *string
	ClientUUID      *string // canonical lowercase UUID; stored in full, never published
	ClientUUIDKind  *string // offline or other; nil whenever ClientUUID is nil
	Stage           Stage
}

// Geo is the network data of one address, taken from the events of a batch.
type Geo struct {
	ASN     *int32
	ASOrg   *string
	Country *string // two-letter ISO code, upper case
}

// Batch is written in one transaction together with the new ingestion position.
type Batch struct {
	Events   []Event
	Sessions []SessionUpdate
	Geo      map[netip.Addr]Geo
	// Cursor is the new ingestion position. It never moves backwards. The zero value leaves it unchanged.
	Cursor time.Time
}

// WriteResult reports what a batch did.
type WriteResult struct {
	Inserted          int // events newly stored; duplicates by dedup key are not counted
	SkippedSuppressed int // events dropped because their address is suppressed
}

// BotRow is one bot profile.
type BotRow struct {
	IP        netip.Addr
	ASN       *int32
	ASOrg     *string
	Country   *string
	FirstSeen time.Time
	LastSeen  time.Time
	Sessions  int
	MaxStage  Stage
	LastBrand *string
	Usernames []string // at most 20 distinct, most recent first

	// ClientUUIDPrefix and ClientUUIDKind are the client identity of the bot's most recent session
	// with a UUID. Only BotsByAddress fills them.
	ClientUUIDPrefix *string
	ClientUUIDKind   *string
}

// Keyset is the position after which the next bot page starts. Only the field of the active
// SortKey is used: Time for first_seen and last_seen, Count for sessions. IP breaks ties.
type Keyset struct {
	Time  time.Time
	Count int
	IP    netip.Addr
}

// BotFilter selects bots for the list. Zero values mean "no filter".
type BotFilter struct {
	Sort    SortKey // required
	Stage   Stage   // StageNone for any stage
	Country string  // "" for any, otherwise two upper-case letters
	Query   string  // "" for any; raw text, LIKE metacharacters match literally
	After   *Keyset // nil for the first page
	Limit   int     // rows to return, at most this many

	ASN      int32  // 0 for any, otherwise a positive ASN
	Protocol string // "" for any; otherwise the canonical decimal protocol version
	Brand    string // "" for any; otherwise lower-case; matches a session with this brand
	Username string // "" for any; otherwise lower-case; matches a session with this username
	Server   string // "" for any; otherwise lower-case; matches a session with this server address
}

// GroupBy is the grouping of the group list.
type GroupBy string

// Groupings accepted by the group list.
const (
	GroupByASN      GroupBy = "asn"
	GroupByCountry  GroupBy = "country"
	GroupByProtocol GroupBy = "protocol"
)

// GroupSort is the ordering of the group list. All orderings are descending.
type GroupSort string

// Orderings accepted by the group list.
const (
	GroupSortBots     GroupSort = "bots"
	GroupSortSessions GroupSort = "sessions"
	GroupSortLastSeen GroupSort = "last_seen"
)

// GroupKeyUnknown is the key of the group of rows without the grouping value.
const GroupKeyUnknown = "unknown"

// GroupFilter selects the groups of the group list.
type GroupFilter struct {
	By    GroupBy   // required
	Sort  GroupSort // required
	Limit int       // groups to return, at most this many
}

// GroupRow is one group of the group list. Fields that the grouping does not fill are nil.
type GroupRow struct {
	Key             string // decimal ASN, upper-case country, decimal protocol version, or GroupKeyUnknown
	ASN             *int32 // by asn only
	ASOrg           *string
	Country         *string // by country only
	ProtocolVersion *int32  // by protocol only
	Bots            int
	Sessions        int
	FirstSeen       time.Time
	LastSeen        time.Time
	MaxStage        Stage // StageNone when no stage is known
}

// EventView is one stored event as published.
type EventView struct {
	Time          time.Time
	Kind          string
	Command       *string
	Text          *string
	PayloadKind   *string
	PayloadSource *string
}

// SessionView is one stored session as published.
type SessionView struct {
	SessionID        string
	StartedAt        time.Time
	EndedAt          *time.Time
	DurationMs       *int32
	ProtocolVersion  *string
	Intent           *string
	ServerAddress    *string
	Username         *string
	Brand            *string
	ClientUUIDPrefix *string // first eight lowercase hex characters of the client UUID; never the full value
	ClientUUIDKind   *string
	Stage            Stage
	Events           []EventView // time order; empty in activity rows
}

// BotDetail is one bot with its most recent sessions.
type BotDetail struct {
	Bot      BotRow
	Sessions []SessionView // newest first
}

// ActivityRow is one session with the bot it belongs to.
type ActivityRow struct {
	IP      netip.Addr
	Country *string
	ASN     *int32
	ASOrg   *string
	Session SessionView // Events is empty
}

// RetentionResult counts the rows deleted by one retention run.
type RetentionResult struct {
	Events   int64
	Sessions int64
	Bots     int64
}

// SuppressResult counts the rows removed by Suppress. It never carries the reason.
type SuppressResult struct {
	Events            int64
	Sessions          int64
	Bots              int64
	AlreadySuppressed bool
}

// Store is the durable store of Strix.
//
// Public reads exclude suppressed addresses. Writes that come from ingestion skip suppressed
// addresses inside their transaction.
type Store interface {
	// Cursor returns the stored ingestion position. ok is false before the first batch.
	Cursor(ctx context.Context) (position time.Time, ok bool, err error)

	// WriteBatch stores sessions, events, derived bot rows and the cursor in one transaction.
	WriteBatch(ctx context.Context, b Batch) (WriteResult, error)

	// SessionAddresses returns the address of each stored session among sessionIDs, keyed by the
	// canonical session ID. A session ID that is not stored is absent from the map. Empty input
	// returns an empty map without a query.
	SessionAddresses(ctx context.Context, sessionIDs []string) (map[string]netip.Addr, error)

	// ListBots returns up to f.Limit bots in the order of f.Sort.
	ListBots(ctx context.Context, f BotFilter) ([]BotRow, error)

	// BotsByAddress returns the public bots among ips, in the order of ips. Addresses that are
	// suppressed or have no bot row are absent. The caller bounds the length of ips.
	BotsByAddress(ctx context.Context, ips []netip.Addr) ([]BotRow, error)

	// Groups returns up to f.Limit groups of the public bots, grouped by f.By and ordered by f.Sort
	// descending, then by key ascending in byte order. Suppressed addresses are not counted.
	Groups(ctx context.Context, f GroupFilter) ([]GroupRow, error)

	// BotDetail returns one bot with up to sessionLimit sessions, newest first. Each session holds
	// up to eventLimit events in time order. ok is false when the address is unknown or suppressed.
	BotDetail(ctx context.Context, ip netip.Addr, sessionLimit, eventLimit int) (detail BotDetail, ok bool, err error)

	// Activity returns the newest sessions across all bots, newest first, up to limit rows.
	Activity(ctx context.Context, limit int) ([]ActivityRow, error)

	// UniqueSources counts distinct addresses with a handshake at or after since.
	UniqueSources(ctx context.Context, since time.Time) (int64, error)

	// Retain deletes events and sessions that started or occurred before cutoff, then bot rows
	// without remaining sessions, in chunks of at most chunk rows. Derived bot fields of the
	// remaining bots are recomputed.
	Retain(ctx context.Context, cutoff time.Time, chunk int) (RetentionResult, error)

	// Suppress stores the address in the suppression table (once) and deletes its events, sessions
	// and bot row in one transaction. Calling it again changes nothing.
	Suppress(ctx context.Context, ip netip.Addr, reason string) (SuppressResult, error)
}
