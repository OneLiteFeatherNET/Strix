// Package storetest provides Memory, an in-memory store.Store for unit tests, and RunContract, the
// contract suite that every store implementation must pass.
package storetest

import (
	"cmp"
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/ingest"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// maxUsernames is the number of distinct usernames kept per bot (bot-profiles spec).
const maxUsernames = 20

// Memory is an in-memory store.Store. It is safe for concurrent use. It keeps everything in process
// memory and is meant for tests. Create it with NewMemory.
type Memory struct {
	mu sync.Mutex

	cursor    time.Time
	hasCursor bool

	sessions   map[string]*sessionRow
	events     []storedEvent // insertion order
	dedup      map[string]struct{}
	bots       map[netip.Addr]store.BotRow
	suppressed map[netip.Addr]string // address to reason; the reason is kept and never returned
	offenses   []store.Offense       // rate-limit offenses, insertion order
	offenseSeq int64
	// coordsBuilt is the build time of the stored coordinates of each bot. It lives beside the bot
	// row, as coords_built_at does in the table, and goes with the row (see removeBot).
	coordsBuilt map[netip.Addr]time.Time
}

// sessionRow is a stored session. Its view never carries events.
type sessionRow struct {
	ip         netip.Addr
	view       store.SessionView
	clientUUID *string // the full client UUID; never copied into a view
}

// storedEvent is a stored event with the session and address it belongs to.
type storedEvent struct {
	sessionID string
	ip        netip.Addr
	dedupKey  string
	view      store.EventView
}

var (
	_ store.Store         = (*Memory)(nil)
	_ store.OffenseLedger = (*Memory)(nil)
)

// NewMemory returns an empty store.
func NewMemory() *Memory {
	return &Memory{
		sessions:    make(map[string]*sessionRow),
		dedup:       make(map[string]struct{}),
		bots:        make(map[netip.Addr]store.BotRow),
		suppressed:  make(map[netip.Addr]string),
		coordsBuilt: make(map[netip.Addr]time.Time),
	}
}

// Cursor returns the stored ingestion position. ok is false before the first non-zero cursor.
func (m *Memory) Cursor(_ context.Context) (time.Time, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cursor, m.hasCursor, nil
}

// WriteBatch applies a batch in one critical section. It drops suppressed addresses, merges the
// sessions, inserts the events that are new by dedup key, recomputes the touched bot rows and moves
// the cursor forward. A batch with an event whose session is unknown is rejected before any change.
func (m *Memory) WriteBatch(_ context.Context, b store.Batch) (store.WriteResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var res store.WriteResult

	sessions := make([]store.SessionUpdate, 0, len(b.Sessions))
	batchSessions := make(map[string]struct{}, len(b.Sessions))
	for _, su := range b.Sessions {
		if m.isSuppressed(su.IP) {
			continue
		}
		sessions = append(sessions, su)
		batchSessions[su.SessionID] = struct{}{}
	}
	events := make([]store.Event, 0, len(b.Events))
	for _, ev := range b.Events {
		if m.isSuppressed(ev.IP) {
			res.SkippedSuppressed++
			continue
		}
		events = append(events, ev)
	}

	// An event needs its session, as the foreign key does in PostgreSQL. Checked before any write.
	for _, ev := range events {
		_, inBatch := batchSessions[ev.SessionID]
		_, stored := m.sessions[ev.SessionID]
		if !inBatch && !stored {
			return store.WriteResult{}, fmt.Errorf("storetest: event references unknown session %s", ev.SessionID)
		}
	}

	touched := make(map[netip.Addr]struct{})
	for _, su := range sessions {
		touched[m.upsertSession(su)] = struct{}{}
	}

	for _, ev := range events {
		key := string(ev.DedupKey)
		if _, dup := m.dedup[key]; dup {
			continue
		}
		m.dedup[key] = struct{}{}
		m.events = append(m.events, storedEvent{
			sessionID: ev.SessionID,
			ip:        ev.IP,
			dedupKey:  key,
			view: store.EventView{
				Time:          microsecond(ev.Time),
				Kind:          ev.Kind,
				Command:       copyPtr(ev.Command),
				Text:          copyPtr(ev.Text),
				PayloadKind:   copyPtr(ev.PayloadKind),
				PayloadSource: copyPtr(ev.PayloadSource),
			},
		})
		res.Inserted++
	}

	for ip := range touched {
		m.refreshBot(ip)
		if g, ok := b.Geo[ip]; ok {
			m.applyGeo(ip, g)
		}
	}

	if !b.Cursor.IsZero() {
		if c := microsecond(b.Cursor); !m.hasCursor || c.After(m.cursor) {
			m.cursor, m.hasCursor = c, true
		}
	}
	return res, nil
}

// SessionAddresses returns the address of each stored session among sessionIDs. Unknown IDs are
// absent from the result.
func (m *Memory) SessionAddresses(_ context.Context, sessionIDs []string) (map[string]netip.Addr, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make(map[string]netip.Addr, len(sessionIDs))
	for _, id := range sessionIDs {
		if row, ok := m.sessions[id]; ok {
			out[id] = row.ip
		}
	}
	return out, nil
}

// ListBots returns up to f.Limit bots with at least one session, in the order of f.Sort, after the
// keyset position when one is given.
func (m *Memory) ListBots(_ context.Context, f store.BotFilter) ([]store.BotRow, error) {
	if err := checkSortKey(f.Sort); err != nil {
		return nil, err
	}
	if f.Limit < 0 {
		return nil, fmt.Errorf("storetest: negative limit %d", f.Limit)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var position *store.BotRow
	if f.After != nil {
		pos := store.BotRow{IP: f.After.IP}
		switch f.Sort {
		case store.SortLastSeen:
			pos.LastSeen = microsecond(f.After.Time)
		case store.SortFirstSeen:
			pos.FirstSeen = microsecond(f.After.Time)
		case store.SortSessions:
			pos.Sessions = f.After.Count
		}
		position = &pos
	}

	rows := make([]store.BotRow, 0)
	for ip, bot := range m.bots {
		if m.isSuppressed(ip) {
			continue
		}
		if f.Stage != store.StageNone && bot.MaxStage != f.Stage {
			continue
		}
		if f.Country != "" && (bot.Country == nil || *bot.Country != f.Country) {
			continue
		}
		if f.Query != "" && !matchesQuery(bot, f.Query) {
			continue
		}
		if !m.matchesSessionFilters(ip, bot, f) {
			continue
		}
		if position != nil && order(*position, bot, f.Sort) >= 0 {
			continue
		}
		if f.RateLimited && m.activeBan(ip, f.Window.Now) == nil {
			continue
		}
		rows = append(rows, bot)
	}
	slices.SortFunc(rows, func(a, b store.BotRow) int { return order(a, b, f.Sort) })
	if len(rows) > f.Limit {
		rows = rows[:f.Limit]
	}
	for i := range rows {
		rows[i] = cloneBot(rows[i])
		m.decorate(&rows[i], f.Window)
	}
	return rows, nil
}

// BotsByAddress returns the public bots among ips, in the order of ips.
func (m *Memory) BotsByAddress(_ context.Context, ips []netip.Addr, w store.OffenseWindow) ([]store.BotRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.BotRow
	for _, ip := range ips {
		bot, ok := m.bots[ip]
		if !ok || m.isSuppressed(ip) {
			continue
		}
		bot = cloneBot(bot)
		bot.ClientUUIDPrefix, bot.ClientUUIDKind = latestClientIdentity(m.sessionsOf(ip))
		m.decorate(&bot, w)
		out = append(out, bot)
	}
	return out, nil
}

// latestClientIdentity returns the prefix and kind of the first session that has a client UUID. The
// sessions must be newest first.
func latestClientIdentity(sessions []*sessionRow) (prefix, kind *string) {
	for _, s := range sessions {
		if s.view.ClientUUIDPrefix != nil {
			return copyPtr(s.view.ClientUUIDPrefix), copyPtr(s.view.ClientUUIDKind)
		}
	}
	return nil, nil
}

// matchesSessionFilters reports whether a bot matches the ASN filter and each session filter. Every
// session filter is evaluated over the sessions of the bot on its own.
func (m *Memory) matchesSessionFilters(ip netip.Addr, bot store.BotRow, f store.BotFilter) bool {
	if f.ASN != 0 && (bot.ASN == nil || *bot.ASN != f.ASN) {
		return false
	}
	if f.Protocol == "" && f.Brand == "" && f.Username == "" && f.Server == "" {
		return true
	}
	var protocol, brand, username, server bool
	for _, row := range m.sessionsOf(ip) {
		v := row.view
		protocol = protocol || f.Protocol != "" && v.ProtocolVersion != nil && *v.ProtocolVersion == f.Protocol
		brand = brand || f.Brand != "" && v.Brand != nil && strings.ToLower(*v.Brand) == f.Brand
		username = username || f.Username != "" && v.Username != nil && strings.ToLower(*v.Username) == f.Username
		server = server || f.Server != "" && v.ServerAddress != nil && strings.ToLower(*v.ServerAddress) == f.Server
	}
	return (f.Protocol == "" || protocol) && (f.Brand == "" || brand) &&
		(f.Username == "" || username) && (f.Server == "" || server)
}

// Groups returns up to f.Limit groups of the visible bots. Groups by network or country take the
// bot rows; groups by protocol take the sessions with a canonical protocol version.
func (m *Memory) Groups(_ context.Context, f store.GroupFilter) ([]store.GroupRow, error) {
	if err := checkGroupFilter(f); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	groups := make(map[string]*groupAcc)
	for ip, bot := range m.bots {
		if m.isSuppressed(ip) {
			continue
		}
		if f.By == store.GroupByProtocol {
			m.addProtocolSessions(groups, ip, bot)
			continue
		}
		key := store.GroupKeyUnknown
		switch {
		case f.By == store.GroupByASN && bot.ASN != nil:
			key = strconv.FormatInt(int64(*bot.ASN), 10)
		case f.By == store.GroupByCountry && bot.Country != nil:
			key = *bot.Country
		}
		acc := groupFor(groups, key)
		acc.add(bot.Sessions, bot.FirstSeen, bot.LastSeen, bot.MaxStage)
		if f.By == store.GroupByASN && bot.ASOrg != nil {
			acc.offerOrg(ip, bot.LastSeen, bot.ASOrg)
		}
	}

	rows := make([]store.GroupRow, 0, len(groups))
	for key, acc := range groups {
		rows = append(rows, acc.row(key, f.By))
	}
	slices.SortFunc(rows, func(a, b store.GroupRow) int { return compareGroups(a, b, f.Sort) })
	if len(rows) > f.Limit {
		rows = rows[:f.Limit]
	}
	return rows, nil
}

// groupAcc accumulates the figures of one group.
type groupAcc struct {
	bots      int
	sessions  int
	first     time.Time
	last      time.Time
	maxStage  store.Stage
	org       *string
	orgLast   time.Time // last seen of the bot that supplied org
	orgIP     netip.Addr
	protoBots map[netip.Addr]struct{} // bots counted in a protocol group
}

// groupFor returns the accumulator of key, creating it when needed.
func groupFor(groups map[string]*groupAcc, key string) *groupAcc {
	acc, ok := groups[key]
	if !ok {
		acc = &groupAcc{}
		groups[key] = acc
	}
	return acc
}

// add folds one bot into the group.
func (a *groupAcc) add(sessions int, first, last time.Time, stage store.Stage) {
	a.bots++
	if a.bots == 1 || first.Before(a.first) {
		a.first = first
	}
	if a.bots == 1 || last.After(a.last) {
		a.last = last
	}
	a.sessions += sessions
	a.maxStage = max(a.maxStage, stage)
}

// offerOrg keeps the organisation name of the bot with the latest last seen that has one. Ties go
// to the higher address, as in the bot list.
func (a *groupAcc) offerOrg(ip netip.Addr, last time.Time, org *string) {
	if a.org == nil || last.After(a.orgLast) || (last.Equal(a.orgLast) && ip.Compare(a.orgIP) > 0) {
		a.org = copyPtr(org)
		a.orgLast = last
		a.orgIP = ip
	}
}

// row returns the group row of key for the grouping by.
func (a *groupAcc) row(key string, by store.GroupBy) store.GroupRow {
	row := store.GroupRow{
		Key:       key,
		Bots:      a.bots,
		Sessions:  a.sessions,
		FirstSeen: a.first,
		LastSeen:  a.last,
		MaxStage:  a.maxStage,
	}
	if key == store.GroupKeyUnknown {
		return row
	}
	switch by {
	case store.GroupByASN:
		n, _ := strconv.ParseInt(key, 10, 32)
		row.ASN = int32Ref(int32(n))
		row.ASOrg = a.org
	case store.GroupByCountry:
		row.Country = &key
	case store.GroupByProtocol:
		n, _ := strconv.ParseInt(key, 10, 32)
		row.ProtocolVersion = int32Ref(int32(n))
	}
	return row
}

// addProtocolSessions counts the sessions of a bot in the protocol groups. A bot counts once in each
// group it has a session in; its figures are the bot's own.
func (m *Memory) addProtocolSessions(groups map[string]*groupAcc, ip netip.Addr, bot store.BotRow) {
	for _, row := range m.sessionsOf(ip) {
		key := protocolKey(row.view.ProtocolVersion)
		acc := groupFor(groups, key)
		acc.sessions++
		if acc.protoBots == nil {
			acc.protoBots = make(map[netip.Addr]struct{})
		}
		if _, counted := acc.protoBots[ip]; !counted {
			acc.protoBots[ip] = struct{}{}
			acc.add(0, bot.FirstSeen, bot.LastSeen, bot.MaxStage)
		}
	}
}

// protocolKey returns the group key of a protocol version: the version when it is a canonical decimal
// integer, unknown otherwise.
func protocolKey(v *string) string {
	if v == nil || !canonicalProtocol(*v) {
		return store.GroupKeyUnknown
	}
	return *v
}

// canonicalProtocol reports whether s is 0 or a decimal integer without leading zeros, with an
// optional minus sign, of at most nine digits. It is the same rule as the PostgreSQL group query.
func canonicalProtocol(s string) bool {
	if s == "0" {
		return true
	}
	body := strings.TrimPrefix(s, "-")
	if body == "" || len(body) > 9 || body[0] < '1' || body[0] > '9' {
		return false
	}
	for i := 0; i < len(body); i++ {
		if body[i] < '0' || body[i] > '9' {
			return false
		}
	}
	return true
}

// checkGroupFilter reports an error for a grouping, an ordering or a limit that the group list does
// not support.
func checkGroupFilter(f store.GroupFilter) error {
	switch f.By {
	case store.GroupByASN, store.GroupByCountry, store.GroupByProtocol:
	default:
		return fmt.Errorf("storetest: unknown grouping %q", f.By)
	}
	switch f.Sort {
	case store.GroupSortBots, store.GroupSortSessions, store.GroupSortLastSeen:
	default:
		return fmt.Errorf("storetest: unknown group sort %q", f.Sort)
	}
	if f.Limit < 0 {
		return fmt.Errorf("storetest: negative limit %d", f.Limit)
	}
	return nil
}

// compareGroups orders two groups by the sort value descending, then by key ascending as bytes.
func compareGroups(a, b store.GroupRow, sort store.GroupSort) int {
	switch sort {
	case store.GroupSortSessions:
		if c := cmp.Compare(b.Sessions, a.Sessions); c != 0 {
			return c
		}
	case store.GroupSortLastSeen:
		if c := b.LastSeen.Compare(a.LastSeen); c != 0 {
			return c
		}
	default:
		if c := cmp.Compare(b.Bots, a.Bots); c != 0 {
			return c
		}
	}
	return strings.Compare(a.Key, b.Key)
}

// int32Ref returns a pointer to v.
func int32Ref(v int32) *int32 { return &v }

// BotDetail returns one bot with its newest sessions, each with its earliest events. ok is false
// for an unknown or suppressed address.
func (m *Memory) BotDetail(_ context.Context, ip netip.Addr, sessionLimit, eventLimit int, w store.OffenseWindow) (store.BotDetail, bool, error) {
	if sessionLimit < 0 || eventLimit < 0 {
		return store.BotDetail{}, false, fmt.Errorf("storetest: negative limit")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	bot, ok := m.bots[ip]
	if !ok || m.isSuppressed(ip) {
		return store.BotDetail{}, false, nil
	}
	sessions := m.sessionsOf(ip)
	if len(sessions) > sessionLimit {
		sessions = sessions[:sessionLimit]
	}
	views := make([]store.SessionView, 0, len(sessions))
	for _, s := range sessions {
		views = append(views, cloneSession(s.view, m.eventsOf(s.view.SessionID, eventLimit)))
	}
	detail := cloneBot(bot)
	m.decorate(&detail, w)
	return store.BotDetail{Bot: detail, Sessions: views}, true, nil
}

// Activity returns the newest sessions of all visible bots, newest first, without events.
func (m *Memory) Activity(_ context.Context, limit int) ([]store.ActivityRow, error) {
	if limit < 0 {
		return nil, fmt.Errorf("storetest: negative limit %d", limit)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var rows []*sessionRow
	for _, row := range m.sessions {
		if m.isSuppressed(row.ip) {
			continue
		}
		if _, ok := m.bots[row.ip]; !ok {
			continue
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, newestFirst)
	if len(rows) > limit {
		rows = rows[:limit]
	}

	out := make([]store.ActivityRow, 0, len(rows))
	for _, row := range rows {
		bot := m.bots[row.ip]
		out = append(out, store.ActivityRow{
			IP:      row.ip,
			Country: copyPtr(bot.Country),
			ASN:     copyPtr(bot.ASN),
			ASOrg:   copyPtr(bot.ASOrg),
			Coords:  copyCoords(bot.Coords),
			Session: cloneSession(row.view, []store.EventView{}),
		})
	}
	return out, nil
}

// UniqueSources counts the visible addresses with a handshake at or after since.
func (m *Memory) UniqueSources(_ context.Context, since time.Time) (int64, error) {
	since = microsecond(since)
	m.mu.Lock()
	defer m.mu.Unlock()

	seen := make(map[netip.Addr]struct{})
	for _, e := range m.events {
		if e.view.Kind != ingest.EventHandshake || e.view.Time.Before(since) || m.isSuppressed(e.ip) {
			continue
		}
		seen[e.ip] = struct{}{}
	}
	return int64(len(seen)), nil
}

// Retain deletes events before cutoff, then sessions that started before cutoff and have no events
// left, then bot rows last seen before cutoff. The bots that lost rows are recomputed. Each step
// deletes at most chunk rows per pass.
func (m *Memory) Retain(_ context.Context, cutoff time.Time, chunk int) (store.RetentionResult, error) {
	if chunk < 1 {
		return store.RetentionResult{}, fmt.Errorf("storetest: retention chunk must be at least 1, got %d", chunk)
	}
	cutoff = microsecond(cutoff)
	m.mu.Lock()
	defer m.mu.Unlock()

	var res store.RetentionResult
	touched := make(map[netip.Addr]struct{})
	res.Events = drain(chunk, func(limit int) int { return m.deleteEventsBefore(cutoff, limit, touched) })
	res.Sessions = drain(chunk, func(limit int) int { return m.deleteBareSessionsBefore(cutoff, limit, touched) })
	res.Bots = drain(chunk, func(limit int) int { return m.deleteBotsBefore(cutoff, limit) })
	for ip := range touched {
		if _, ok := m.bots[ip]; !ok {
			continue
		}
		if !m.refreshBot(ip) {
			res.Bots++
		}
	}
	kept := m.offenses[:0]
	for _, o := range m.offenses {
		if offenseEnd(o).Before(cutoff) {
			res.Offenses++
			continue
		}
		kept = append(kept, o)
	}
	m.offenses = kept
	return res, nil
}

// Suppress records the address and deletes its events, sessions and bot row. A second call for the
// same address changes nothing and reports AlreadySuppressed.
func (m *Memory) Suppress(_ context.Context, ip netip.Addr, reason string) (store.SuppressResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.isSuppressed(ip) {
		return store.SuppressResult{AlreadySuppressed: true}, nil
	}
	m.suppressed[ip] = reason

	var res store.SuppressResult
	kept := m.events[:0]
	for _, e := range m.events {
		if e.ip == ip {
			delete(m.dedup, e.dedupKey)
			res.Events++
			continue
		}
		kept = append(kept, e)
	}
	m.events = kept
	for id, row := range m.sessions {
		if row.ip == ip {
			delete(m.sessions, id)
			res.Sessions++
		}
	}
	if _, ok := m.bots[ip]; ok {
		m.removeBot(ip)
		res.Bots = 1
	}
	return res, nil
}

// upsertSession merges one session update into the stored session, creating it when needed. It
// returns the address of the session.
func (m *Memory) upsertSession(su store.SessionUpdate) netip.Addr {
	row, ok := m.sessions[su.SessionID]
	if !ok {
		row = &sessionRow{
			ip:   su.IP,
			view: store.SessionView{SessionID: su.SessionID, StartedAt: microsecond(su.StartedAt)},
		}
		m.sessions[su.SessionID] = row
	}
	v := &row.view
	if started := microsecond(su.StartedAt); started.Before(v.StartedAt) {
		v.StartedAt = started
	}
	if su.Stage > v.Stage {
		v.Stage = su.Stage
	}
	if su.EndedAt != nil {
		ended := microsecond(*su.EndedAt)
		v.EndedAt = &ended
	}
	setIfSet(&v.DurationMs, su.DurationMs)
	setIfSet(&v.ProtocolVersion, su.ProtocolVersion)
	setIfSet(&v.Intent, su.Intent)
	setIfSet(&v.ServerAddress, su.ServerAddress)
	setIfSet(&v.Username, su.Username)
	setIfSet(&v.Brand, su.Brand)
	setIfSet(&v.BytesIn, su.BytesIn)
	setIfSet(&v.BytesOut, su.BytesOut)
	if su.ClientUUID != nil {
		// The kind belongs to the UUID of its update, so both are replaced together.
		row.clientUUID = copyPtr(su.ClientUUID)
		v.ClientUUIDPrefix = clientUUIDPrefix(*su.ClientUUID)
		v.ClientUUIDKind = copyPtr(su.ClientUUIDKind)
	}
	return row.ip
}

// clientUUIDPrefix returns the first eight characters of the UUID, its first group: the only form in
// which a client UUID is published.
func clientUUIDPrefix(uuid string) *string {
	p := uuid[:8]
	return &p
}

// refreshBot recomputes the derived fields of the bot row of ip from its stored sessions and events.
// The row is removed when no session is left. It reports whether the row still exists.
func (m *Memory) refreshBot(ip netip.Addr) bool {
	sessions := m.sessionsOf(ip)
	if len(sessions) == 0 {
		m.removeBot(ip)
		return false
	}
	bot := m.bots[ip]
	bot.IP = ip
	bot.Sessions = len(sessions)
	bot.FirstSeen = sessions[len(sessions)-1].view.StartedAt
	bot.MaxStage = store.StageNone
	for _, s := range sessions {
		bot.MaxStage = max(bot.MaxStage, s.view.Stage)
	}
	bot.LastBrand = nil
	for _, s := range sessions {
		if s.view.Brand != nil {
			bot.LastBrand = copyPtr(s.view.Brand)
			break
		}
	}
	bot.Usernames = recentUsernames(sessions)
	bot.LastSeen = m.lastSeenOf(ip, sessions[0].view.StartedAt)
	bot.BytesIn, bot.BytesOut = sumBytes(sessions)
	m.bots[ip] = bot
	return true
}

// applyGeo replaces the geo fields of the bot row that are set in g and keeps the others. The
// coordinates follow the rule of the store: they are set when none is stored, and replaced only by
// a later database build.
func (m *Memory) applyGeo(ip netip.Addr, g store.Geo) {
	bot := m.bots[ip]
	setIfSet(&bot.ASN, g.ASN)
	setIfSet(&bot.ASOrg, g.ASOrg)
	setIfSet(&bot.Country, g.Country)
	if g.CoordsBuiltAt != nil {
		m.applyCoords(&bot, ip, store.CoordsUpdate{IP: ip, Coords: g.Coords, BuiltAt: *g.CoordsBuiltAt})
	}
	m.bots[ip] = bot
}

// applyCoords stores the coordinates of u in bot when the stored build is unset or older than u.BuiltAt.
// It reports whether it stored them.
func (m *Memory) applyCoords(bot *store.BotRow, ip netip.Addr, u store.CoordsUpdate) bool {
	built, has := m.coordsBuilt[ip]
	if has && !built.Before(u.BuiltAt) {
		return false
	}
	bot.Coords = nil
	if u.Coords != nil {
		c := *u.Coords
		bot.Coords = &c
	}
	m.coordsBuilt[ip] = u.BuiltAt.UTC()
	return true
}

// removeBot deletes the bot row of ip together with its coordinate build time.
func (m *Memory) removeBot(ip netip.Addr) {
	delete(m.bots, ip)
	delete(m.coordsBuilt, ip)
}

// BackfillCandidates returns up to limit public bots whose coordinates are unset or built before
// built, in address order.
func (m *Memory) BackfillCandidates(_ context.Context, built time.Time, limit int) ([]netip.Addr, error) {
	if limit < 0 {
		return nil, fmt.Errorf("storetest: negative limit %d", limit)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []netip.Addr
	for ip := range m.bots {
		if m.isSuppressed(ip) {
			continue
		}
		if stored, has := m.coordsBuilt[ip]; has && !stored.Before(built) {
			continue
		}
		out = append(out, ip)
	}
	slices.SortFunc(out, func(a, b netip.Addr) int { return a.Compare(b) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SetCoordinates applies the updates under the rule of applyCoords and returns the number of bots
// changed. It publishes nothing.
func (m *Memory) SetCoordinates(_ context.Context, updates []store.CoordsUpdate) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	changed := 0
	for _, u := range updates {
		bot, ok := m.bots[u.IP]
		if !ok || m.isSuppressed(u.IP) {
			continue
		}
		if m.applyCoords(&bot, u.IP, u) {
			m.bots[u.IP] = bot
			changed++
		}
	}
	return changed, nil
}

// MapPoints returns up to limit points of the public bots with coordinates and a session that started
// at or after cutoff. A bot counts at its current coordinates only.
func (m *Memory) MapPoints(_ context.Context, cutoff time.Time, limit int) ([]store.MapPoint, error) {
	if limit < 0 {
		return nil, fmt.Errorf("storetest: negative limit %d", limit)
	}
	cutoff = microsecond(cutoff)
	m.mu.Lock()
	defer m.mu.Unlock()

	type key struct{ lat, lon float64 }
	groups := make(map[key]*store.MapPoint)
	for ip, bot := range m.bots {
		if bot.Coords == nil || m.isSuppressed(ip) {
			continue
		}
		sessions, last := 0, time.Time{}
		for _, s := range m.sessionsOf(ip) {
			if s.view.StartedAt.Before(cutoff) {
				continue
			}
			sessions++
			last = maxTime(last, s.view.StartedAt)
		}
		if sessions == 0 {
			continue
		}
		k := key{bot.Coords.Lat, bot.Coords.Lon}
		p, ok := groups[k]
		if !ok {
			p = &store.MapPoint{Lat: k.lat, Lon: k.lon}
			groups[k] = p
		}
		p.Bots++
		p.Sessions += sessions
		p.LastSeen = maxTime(p.LastSeen, last)
	}

	out := make([]store.MapPoint, 0, len(groups))
	for _, p := range groups {
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b store.MapPoint) int {
		return cmp.Or(cmp.Compare(b.Bots, a.Bots), cmp.Compare(a.Lat, b.Lat), cmp.Compare(a.Lon, b.Lon))
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// maxTime returns the later of a and b.
func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// copyCoords returns a copy of c, or nil.
func copyCoords(c *store.Coordinates) *store.Coordinates {
	if c == nil {
		return nil
	}
	v := *c
	return &v
}

// sessionsOf returns the stored sessions of ip, newest first.
func (m *Memory) sessionsOf(ip netip.Addr) []*sessionRow {
	var rows []*sessionRow
	for _, row := range m.sessions {
		if row.ip == ip {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, newestFirst)
	return rows
}

// eventsOf returns up to limit events of a session in time order. Events with the same time keep
// their insertion order.
func (m *Memory) eventsOf(sessionID string, limit int) []store.EventView {
	views := make([]store.EventView, 0)
	for _, e := range m.events {
		if e.sessionID == sessionID {
			views = append(views, cloneEvent(e.view))
		}
	}
	slices.SortStableFunc(views, func(a, b store.EventView) int { return a.Time.Compare(b.Time) })
	if len(views) > limit {
		views = views[:limit]
	}
	return views
}

// lastSeenOf returns the latest event time of ip. An address without events falls back to the start
// of its newest session.
func (m *Memory) lastSeenOf(ip netip.Addr, newestStart time.Time) time.Time {
	var last time.Time
	found := false
	for _, e := range m.events {
		if e.ip == ip && (!found || e.view.Time.After(last)) {
			last = e.view.Time
			found = true
		}
	}
	if !found {
		return newestStart
	}
	return last
}

// deleteEventsBefore removes up to limit events that occurred before cutoff and records their
// addresses. It returns the number removed.
func (m *Memory) deleteEventsBefore(cutoff time.Time, limit int, touched map[netip.Addr]struct{}) int {
	removed := 0
	kept := m.events[:0]
	for _, e := range m.events {
		if removed < limit && e.view.Time.Before(cutoff) {
			removed++
			touched[e.ip] = struct{}{}
			delete(m.dedup, e.dedupKey)
			continue
		}
		kept = append(kept, e)
	}
	m.events = kept
	return removed
}

// deleteBareSessionsBefore removes up to limit sessions that started before cutoff and have no
// events left. It records their addresses and returns the number removed.
func (m *Memory) deleteBareSessionsBefore(cutoff time.Time, limit int, touched map[netip.Addr]struct{}) int {
	withEvents := make(map[string]struct{}, len(m.events))
	for _, e := range m.events {
		withEvents[e.sessionID] = struct{}{}
	}
	removed := 0
	for id, row := range m.sessions {
		if removed == limit {
			break
		}
		if !row.view.StartedAt.Before(cutoff) {
			continue
		}
		if _, ok := withEvents[id]; ok {
			continue
		}
		touched[row.ip] = struct{}{}
		delete(m.sessions, id)
		removed++
	}
	return removed
}

// deleteBotsBefore removes up to limit bot rows last seen before cutoff and returns the number removed.
func (m *Memory) deleteBotsBefore(cutoff time.Time, limit int) int {
	removed := 0
	for ip, bot := range m.bots {
		if removed == limit {
			break
		}
		if bot.LastSeen.Before(cutoff) {
			m.removeBot(ip)
			removed++
		}
	}
	return removed
}

func (m *Memory) isSuppressed(ip netip.Addr) bool {
	_, ok := m.suppressed[ip]
	return ok
}

// drain calls step, which removes at most limit rows per call, until a call removes nothing. It
// returns the total.
func drain(limit int, step func(limit int) int) int64 {
	var total int64
	for {
		n := step(limit)
		if n == 0 {
			return total
		}
		total += int64(n)
	}
}

// newestFirst orders sessions by start time, then by session id, both descending.
func newestFirst(a, b *sessionRow) int {
	if c := b.view.StartedAt.Compare(a.view.StartedAt); c != 0 {
		return c
	}
	return strings.Compare(b.view.SessionID, a.view.SessionID)
}

// recentUsernames returns up to maxUsernames distinct usernames in the order of their most recent
// use. sessions must be newest first.
func recentUsernames(sessions []*sessionRow) []string {
	names := []string{}
	seen := make(map[string]struct{})
	for _, s := range sessions {
		if s.view.Username == nil {
			continue
		}
		name := *s.view.Username
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
		if len(names) == maxUsernames {
			break
		}
	}
	return names
}

// checkSortKey reports an error for a sort key that the bot list does not support.
func checkSortKey(key store.SortKey) error {
	switch key {
	case store.SortLastSeen, store.SortFirstSeen, store.SortSessions:
		return nil
	}
	return fmt.Errorf("storetest: unknown sort key %q", key)
}

// order compares two bots in listing order: by the sort key descending, then by address descending.
// It returns a negative number when a is listed before b.
func order(a, b store.BotRow, key store.SortKey) int {
	switch key {
	case store.SortLastSeen:
		if c := b.LastSeen.Compare(a.LastSeen); c != 0 {
			return c
		}
	case store.SortFirstSeen:
		if c := b.FirstSeen.Compare(a.FirstSeen); c != 0 {
			return c
		}
	case store.SortSessions:
		if c := cmp.Compare(b.Sessions, a.Sessions); c != 0 {
			return c
		}
	}
	return b.IP.Compare(a.IP)
}

// matchesQuery reports whether the address starts with q or the AS organisation contains q, ignoring
// case. q is literal text: LIKE metacharacters have no meaning.
func matchesQuery(bot store.BotRow, q string) bool {
	needle := strings.ToLower(q)
	if strings.HasPrefix(strings.ToLower(bot.IP.String()), needle) {
		return true
	}
	return bot.ASOrg != nil && strings.Contains(strings.ToLower(*bot.ASOrg), needle)
}

// microsecond converts t to UTC and drops sub-microsecond precision, as PostgreSQL timestamptz does.
func microsecond(t time.Time) time.Time {
	return t.UTC().Truncate(time.Microsecond)
}

// copyPtr returns a pointer to a copy of *p, or nil when p is nil.
func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// setIfSet replaces *dst with a copy of src when src is set, and keeps *dst otherwise.
func setIfSet[T any](dst **T, src *T) {
	if src != nil {
		*dst = copyPtr(src)
	}
}

// cloneBot returns a copy of the row that shares no memory with the store.
func cloneBot(b store.BotRow) store.BotRow {
	b.ASN = copyPtr(b.ASN)
	b.ASOrg = copyPtr(b.ASOrg)
	b.Country = copyPtr(b.Country)
	b.LastBrand = copyPtr(b.LastBrand)
	b.Usernames = slices.Clone(b.Usernames)
	b.ClientUUIDPrefix = copyPtr(b.ClientUUIDPrefix)
	b.ClientUUIDKind = copyPtr(b.ClientUUIDKind)
	b.BytesIn = copyPtr(b.BytesIn)
	b.BytesOut = copyPtr(b.BytesOut)
	b.Coords = copyCoords(b.Coords)
	if b.ActiveBan != nil {
		ban := *b.ActiveBan
		b.ActiveBan = &ban
	}
	return b
}

// cloneSession returns a copy of the view with the given events and no memory shared with the store.
func cloneSession(v store.SessionView, events []store.EventView) store.SessionView {
	v.EndedAt = copyPtr(v.EndedAt)
	v.DurationMs = copyPtr(v.DurationMs)
	v.ProtocolVersion = copyPtr(v.ProtocolVersion)
	v.Intent = copyPtr(v.Intent)
	v.ServerAddress = copyPtr(v.ServerAddress)
	v.Username = copyPtr(v.Username)
	v.Brand = copyPtr(v.Brand)
	v.ClientUUIDPrefix = copyPtr(v.ClientUUIDPrefix)
	v.ClientUUIDKind = copyPtr(v.ClientUUIDKind)
	v.BytesIn = copyPtr(v.BytesIn)
	v.BytesOut = copyPtr(v.BytesOut)
	v.Events = events
	return v
}

// cloneEvent returns a copy of the view that shares no memory with the store.
func cloneEvent(v store.EventView) store.EventView {
	v.Command = copyPtr(v.Command)
	v.Text = copyPtr(v.Text)
	v.PayloadKind = copyPtr(v.PayloadKind)
	v.PayloadSource = copyPtr(v.PayloadSource)
	return v
}

// sumBytes returns the sums of the byte counts of the sessions. A sum is nil when no session has a
// value for it.
func sumBytes(sessions []*sessionRow) (in, out *int64) {
	var sumIn, sumOut int64
	var anyIn, anyOut bool
	for _, s := range sessions {
		if s.view.BytesIn != nil {
			sumIn += *s.view.BytesIn
			anyIn = true
		}
		if s.view.BytesOut != nil {
			sumOut += *s.view.BytesOut
			anyOut = true
		}
	}
	if anyIn {
		in = &sumIn
	}
	if anyOut {
		out = &sumOut
	}
	return in, out
}

// offenseEnd is the time that ends the relevance of an offense for retention: its release, or its
// ban end while it is open.
func offenseEnd(o store.Offense) time.Time {
	if o.ReleasedAt != nil {
		return *o.ReleasedAt
	}
	return o.BanUntil
}

// offensesOf returns the offenses of ip in insertion order.
func (m *Memory) offensesOf(ip netip.Addr) []store.Offense {
	var out []store.Offense
	for _, o := range m.offenses {
		if o.IP == ip {
			out = append(out, o)
		}
	}
	return out
}

// activeBan returns the open offense of ip whose ban is after now, or nil.
func (m *Memory) activeBan(ip netip.Addr, now time.Time) *store.ActiveBan {
	for _, o := range m.offenses {
		if o.IP == ip && o.ReleasedAt == nil && o.BanUntil.After(now) {
			return &store.ActiveBan{DetectedAt: o.DetectedAt, BanUntil: o.BanUntil}
		}
	}
	return nil
}

// decorate sets the rate-limit fields of a bot from its offenses inside the window.
func (m *Memory) decorate(b *store.BotRow, w store.OffenseWindow) {
	b.ActiveBan = m.activeBan(b.IP, w.Now)
	b.Offenses = 0
	for _, o := range m.offensesOf(b.IP) {
		if o.DetectedAt.After(w.Since) {
			b.Offenses++
		}
	}
}

// OpenOffenses returns the open offenses ordered by address.
func (m *Memory) OpenOffenses(_ context.Context) ([]store.Offense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.Offense
	for _, o := range m.offenses {
		if o.ReleasedAt == nil {
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b store.Offense) int { return a.IP.Compare(b.IP) })
	return out, nil
}

// ApplyOffenses releases the given offenses first, then records the new ones, as the store does in
// one transaction.
func (m *Memory) ApplyOffenses(_ context.Context, c store.OffenseChanges) ([]store.Offense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, rel := range c.Releases {
		for i := range m.offenses {
			if m.offenses[i].IP == rel.IP && m.offenses[i].ReleasedAt == nil {
				at := microsecond(rel.At)
				by := rel.By
				m.offenses[i].ReleasedAt = &at
				m.offenses[i].ReleasedBy = &by
			}
		}
	}
	var created []store.Offense
	for _, op := range c.Opens {
		detected := microsecond(op.DetectedAt)
		var prior []time.Time
		for _, o := range m.offensesOf(op.IP) {
			prior = append(prior, o.DetectedAt)
		}
		n := c.Policy.NumberAt(prior, detected)
		length := c.Policy.Duration(n)
		if op.Fixed > 0 {
			length = op.Fixed
		}
		m.offenseSeq++
		o := store.Offense{
			ID:            m.offenseSeq,
			IP:            op.IP,
			DetectedAt:    detected,
			OffenseNumber: n,
			BanUntil:      detected.Add(length),
		}
		m.offenses = append(m.offenses, o)
		created = append(created, o)
	}
	return created, nil
}

// RateLimitedSources counts the public addresses with an open offense whose ban is active at now.
func (m *Memory) RateLimitedSources(_ context.Context, now time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, o := range m.offenses {
		if o.ReleasedAt == nil && o.BanUntil.After(now) && !m.isSuppressed(o.IP) {
			n++
		}
	}
	return n, nil
}

// TrafficSince sums the bytes of the public sessions that started at or after since.
func (m *Memory) TrafficSince(_ context.Context, since time.Time) (store.Traffic, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var sessions []*sessionRow
	for _, row := range m.sessions {
		if !row.view.StartedAt.Before(microsecond(since)) && !m.isSuppressed(row.ip) {
			sessions = append(sessions, row)
		}
	}
	in, out := sumBytes(sessions)
	return store.Traffic{BytesIn: in, BytesOut: out}, nil
}
