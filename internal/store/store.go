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
	// BytesIn and BytesOut are the payload bytes of the session, from its disconnect record. Nil
	// when the record has no value; a session update with a value replaces the stored one.
	BytesIn  *int64
	BytesOut *int64
}

// Geo is the network data of one address, taken from the events of a batch.
type Geo struct {
	ASN     *int32
	ASOrg   *string
	Country *string // two-letter ISO code, upper case

	// Coords is the approximate location of the address, nil when the database has no entry for it.
	// CoordsBuiltAt is the build time of the database that produced it. It is nil when the lookup
	// did not run, which leaves the stored coordinates unchanged.
	Coords        *Coordinates
	CoordsBuiltAt *time.Time
}

// Coordinates is an approximate location in WGS84 degrees, rounded to one decimal place. Latitude is
// within [-90, 90] and longitude within [-180, 180].
type Coordinates struct {
	Lat float64
	Lon float64
}

// CoordsUpdate sets the coordinates of one bot. A nil Coords stores null coordinates together with
// the build time. The update applies only while the stored coordinates are older than BuiltAt or
// missing.
type CoordsUpdate struct {
	IP      netip.Addr
	Coords  *Coordinates
	BuiltAt time.Time
}

// MapPoint is one point of the map: every public bot at one rounded coordinate pair with a session
// since the cutoff.
type MapPoint struct {
	Lat      float64
	Lon      float64
	Bots     int       // bots at this coordinate
	Sessions int       // their sessions since the cutoff
	LastSeen time.Time // the latest session start among them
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

	// ActiveBan is the open offense of the bot whose ban has not expired at the window's Now. Nil
	// when there is none. Offenses counts the offenses detected inside the window's lookback.
	ActiveBan *ActiveBan
	Offenses  int

	// BytesIn and BytesOut are the sums over the bot's retained sessions. Nil when no session has
	// a value. They are maintained by the write path, never recomputed by a read.
	BytesIn  *int64
	BytesOut *int64

	// Coords is the approximate location of the bot, nil when it has none.
	Coords *Coordinates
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

	// RateLimited keeps only the bots with an active ban at Window.Now.
	RateLimited bool
	// Window tells which offenses count for the rate-limit fields of every returned bot.
	Window OffenseWindow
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
	BytesIn          *int64
	BytesOut         *int64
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
	Coords  *Coordinates // nil when the bot has none
	Session SessionView  // Events is empty
}

// RetentionResult counts the rows deleted by one retention run.
type RetentionResult struct {
	Events   int64
	Sessions int64
	Bots     int64
	Offenses int64
}

// SuppressResult counts the rows removed by Suppress. It never carries the reason.
type SuppressResult struct {
	Events            int64
	Sessions          int64
	Bots              int64
	AlreadySuppressed bool
}

// Offense is one detection of a source address in the firewall table and the ban it started.
// ReleasedAt is nil while the ban is open; ReleasedBy is set when it is released.
type Offense struct {
	ID            int64
	IP            netip.Addr
	DetectedAt    time.Time
	OffenseNumber int
	BanUntil      time.Time
	ReleasedAt    *time.Time
	ReleasedBy    *string // "expiry" or "manual"
}

// ActiveBan is the part of an open offense that the public views show.
type ActiveBan struct {
	DetectedAt time.Time
	BanUntil   time.Time
}

// Release values of Offense.ReleasedBy.
const (
	ReleasedByExpiry = "expiry"
	ReleasedByManual = "manual"
)

// BanPolicy is the escalation of bans. The ban of offense number n lasts Durations[n-1]; every
// number above the list length gets the last duration. Offenses detected in the Lookback before a
// new detection count toward its number.
type BanPolicy struct {
	Durations []time.Duration
	Lookback  time.Duration
}

// Duration returns the ban length of offense number n, counted from 1. It panics on an empty
// policy, which configuration rejects.
func (p BanPolicy) Duration(n int) time.Duration {
	if n < 1 {
		n = 1
	}
	if n > len(p.Durations) {
		n = len(p.Durations)
	}
	return p.Durations[n-1]
}

// NewOffense is one offense to record. Fixed zero means the ban length comes from the policy for
// the offense's number; a positive Fixed is the length of a manual ban.
type NewOffense struct {
	IP         netip.Addr
	DetectedAt time.Time
	Fixed      time.Duration
}

// OffenseRelease closes the open offense of one address at At.
type OffenseRelease struct {
	IP netip.Addr
	At time.Time
	By string // ReleasedByExpiry or ReleasedByManual
}

// OffenseChanges is the write of one reconciliation cycle. It is applied in one transaction.
type OffenseChanges struct {
	Policy   BanPolicy
	Opens    []NewOffense
	Releases []OffenseRelease
}

// OffenseWindow tells the public reads which offenses count: an offense is active while its
// BanUntil is after Now and it is open; it counts toward the lookback when it was detected after
// Since.
type OffenseWindow struct {
	Now   time.Time
	Since time.Time
}

// Traffic is the sum of payload bytes over a set of sessions. A nil field means no session had a
// value.
type Traffic struct {
	BytesIn  *int64
	BytesOut *int64
}

// OffenseLedger is the write side of the rate-limit state, used by the ban reconciler and the
// operator commands. The public reads use Store.
type OffenseLedger interface {
	// OpenOffenses returns every offense whose ban is still open, ordered by address.
	OpenOffenses(ctx context.Context) ([]Offense, error)

	// ApplyOffenses records the opened offenses and the releases in one transaction. Each new
	// offense gets the number of the detections inside the policy's lookback before its detection,
	// plus one, and its ban length from the policy unless Fixed is set. It returns the recorded
	// offenses in the order of changes.Opens.
	ApplyOffenses(ctx context.Context, changes OffenseChanges) ([]Offense, error)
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
	BotsByAddress(ctx context.Context, ips []netip.Addr, w OffenseWindow) ([]BotRow, error)

	// Groups returns up to f.Limit groups of the public bots, grouped by f.By and ordered by f.Sort
	// descending, then by key ascending in byte order. Suppressed addresses are not counted.
	Groups(ctx context.Context, f GroupFilter) ([]GroupRow, error)

	// BotDetail returns one bot with up to sessionLimit sessions, newest first. Each session holds
	// up to eventLimit events in time order. ok is false when the address is unknown or suppressed.
	BotDetail(ctx context.Context, ip netip.Addr, sessionLimit, eventLimit int, w OffenseWindow) (detail BotDetail, ok bool, err error)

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

	// RateLimitedSources counts the public addresses with an open offense whose ban is active at now.
	RateLimitedSources(ctx context.Context, now time.Time) (int64, error)

	// TrafficSince sums the bytes of the public sessions that started at or after since and have a
	// value. Each sum is nil when no such session has a value.
	TrafficSince(ctx context.Context, since time.Time) (Traffic, error)

	// BackfillCandidates returns up to limit public bot addresses whose coordinates are unset or were
	// built before built, in address order.
	BackfillCandidates(ctx context.Context, built time.Time, limit int) ([]netip.Addr, error)

	// SetCoordinates applies the updates in one transaction and returns the number of bots changed.
	// Each update applies only where the stored coordinates are unset or older than its BuiltAt.
	// It publishes nothing to the activity stream.
	SetCoordinates(ctx context.Context, updates []CoordsUpdate) (int, error)

	// MapPoints returns up to limit points of the public bots that have coordinates and a session
	// starting at or after cutoff, sorted by Bots descending, then Lat and Lon ascending.
	MapPoints(ctx context.Context, cutoff time.Time, limit int) ([]MapPoint, error)
}
