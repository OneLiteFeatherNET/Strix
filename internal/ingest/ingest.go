// Package ingest copies Lanius events from Loki into the store. A cycle reads the lines after the
// stored position, writes each page as one batch that also moves the position, and returns. Run
// repeats cycles on the clock.
package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/geo"
	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// defaultJob is the default of STRIX_JOB, the Loki stream selector value.
const defaultJob = "lanius"

// LokiQuerier reads log lines. *loki.Client implements it.
type LokiQuerier interface {
	QueryRange(ctx context.Context, req loki.Request) ([]loki.Entry, error)
}

// Leader decides whether this replica ingests. Acquire runs at the start of every cycle.
type Leader interface {
	Acquire(ctx context.Context) (held bool, err error)
}

// Options configures the ingester. A zero value takes the default named in its comment.
type Options struct {
	Job         string        // Loki stream selector value, default "lanius"
	Interval    time.Duration // wait between cycles, default 30s
	PageLimit   int           // lines per Loki request, default 5000
	MaxRequests int           // Loki requests per cycle, default 20
	Overlap     time.Duration // the stored position lags the newest line by this, default 60s
	EndLag      time.Duration // lines newer than now minus this are not read yet, default 10s
	Retention   time.Duration // Loki retention; the start is never earlier than now minus this, default 168h
	BehindAlert time.Duration // error log when the stored position is older than this, default 1h
	MaxBackoff  time.Duration // cap of the retry wait after a failed cycle, default 5m
	Clock       clock.Clock   // default clock.System{}
	Logger      *slog.Logger  // default slog.Default()
	Geo         geo.Locator   // approximate locations of the bot addresses; nil disables the lookup
}

func (o Options) withDefaults() Options {
	if o.Job == "" {
		o.Job = defaultJob
	}
	if o.Interval <= 0 {
		o.Interval = 30 * time.Second
	}
	if o.PageLimit <= 0 {
		o.PageLimit = 5000
	}
	if o.MaxRequests <= 0 {
		o.MaxRequests = 20
	}
	if o.Overlap <= 0 {
		o.Overlap = 60 * time.Second
	}
	if o.EndLag <= 0 {
		o.EndLag = 10 * time.Second
	}
	if o.Retention <= 0 {
		o.Retention = 7 * 24 * time.Hour
	}
	if o.BehindAlert <= 0 {
		o.BehindAlert = time.Hour
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = 5 * time.Minute
	}
	if o.Clock == nil {
		o.Clock = clock.System{}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return o
}

// CycleResult reports what one cycle did.
type CycleResult struct {
	Leader      bool           // false when another replica holds the lock; nothing was read
	Pages       int            // pages written, each as one batch
	Lines       int            // lines read from Loki, including lines that were skipped or read again
	Inserted    int            // events newly stored
	Skipped     map[string]int // skipped lines by reason, see the Reason constants
	Dropped     map[string]int // identity values dropped from stored lines by reason, see the Reason constants
	MorePending bool           // the request cap was reached while full pages came back
	CursorAge   time.Duration  // age of the stored position at the end of the cycle; 0 without one
}

// Ingester copies Lanius events into the store. Cycle and Run must not run concurrently.
type Ingester struct {
	opts   Options
	st     store.Store
	lk     LokiQuerier
	leader Leader
	log    *slog.Logger
	geo    geo.Locator // nil when the lookup is disabled
	behind bool        // the behind alert is active; it is logged once per episode
}

// New returns an ingester. Zero options take their defaults.
func New(opts Options, st store.Store, lk LokiQuerier, leader Leader) *Ingester {
	opts = opts.withDefaults()
	return &Ingester{opts: opts, st: st, lk: lk, leader: leader, log: opts.Logger, geo: opts.Geo}
}

// Cycle runs one ingestion cycle. Without the leader lock it returns at once and reads nothing.
// On a Loki or store error it returns the error and the position stays at the last committed
// batch; the counts of the pages written before the error are still returned.
func (i *Ingester) Cycle(ctx context.Context) (res CycleResult, err error) {
	res.Skipped = map[string]int{}
	res.Dropped = map[string]int{}

	held, err := i.leader.Acquire(ctx)
	if err != nil {
		return res, fmt.Errorf("acquire ingestion lock: %w", err)
	}
	if !held {
		return res, nil
	}
	res.Leader = true

	now := i.opts.Clock.Now()
	end := now.Add(-i.opts.EndLag)
	floor := now.Add(-i.opts.Retention)

	position, hasPosition, err := i.st.Cursor(ctx)
	if err != nil {
		return res, fmt.Errorf("read ingestion cursor: %w", err)
	}
	var persisted time.Time // zero until a position is stored
	start := floor
	if hasPosition {
		persisted = position
		i.checkBehind(now.Sub(position))
		if position.After(floor) {
			start = position
		}
	}
	defer func() {
		if !persisted.IsZero() {
			res.CursorAge = now.Sub(persisted)
		}
	}()
	if start.After(end) {
		return res, nil // the position is ahead of the readable window (clock skew)
	}

	readPos := start
	for requests := 1; ; requests++ {
		entries, qerr := i.lk.QueryRange(ctx, loki.Request{
			Query: fmt.Sprintf(LogQLSelectorFormat, i.opts.Job),
			Start: readPos,
			End:   end,
			Limit: i.opts.PageLimit,
		})
		if qerr != nil {
			return res, fmt.Errorf("query loki: %w", qerr)
		}
		if len(entries) == 0 {
			return res, nil
		}

		newest := newestTime(entries)
		advanced := newest.After(readPos)
		persisted, err = i.storePage(ctx, entries, persisted, newest, now, &res)
		if err != nil {
			return res, err
		}
		// Loki starts a request inclusively, so the next page repeats the lines at newest; the dedup
		// key absorbs them.
		readPos = newest
		if len(entries) < i.opts.PageLimit {
			return res, nil // Loki had nothing more in the window
		}
		if !advanced {
			return res, nil // a full page of lines at one timestamp cannot be paged past
		}
		if requests >= i.opts.MaxRequests {
			res.MorePending = true
			return res, nil
		}
	}
}

// storePage writes one page as one batch. The new position is the newest line minus the overlap,
// and it never moves backwards. It returns the new position.
//
// A disconnect line carries no client address. It takes the address of its session: the address of
// the first line of the page that has one, or else the address the store holds for the session. A
// line whose session has no address either is an orphan. An orphan is dropped and counted as
// ReasonOrphanSession, so its session keeps no end time. Orphans are not held back for a later
// page, because holding them would need durable storage. A session row is only built from a line
// with an address, so no session is written without one.
func (i *Ingester) storePage(ctx context.Context, entries []loki.Entry, persisted, newest, now time.Time, res *CycleResult) (time.Time, error) {
	skipped := map[string]int{}
	dropped := map[string]int{}
	lines := make([]parsedLine, 0, len(entries))
	for _, e := range entries {
		p, reason := parseLine(e)
		if reason != "" {
			skipped[reason]++
			continue
		}
		for _, d := range p.dropped {
			dropped[d]++
		}
		lines = append(lines, p)
	}
	addrs, err := i.sessionAddresses(ctx, lines)
	if err != nil {
		return persisted, err
	}

	b := newBatchBuilder()
	for _, p := range lines {
		if !b.add(p, addrs) {
			skipped[ReasonOrphanSession]++
		}
	}
	if i.geo != nil {
		b.locate(i.geo)
	}

	position := newest.Add(-i.opts.Overlap)
	if position.Before(persisted) {
		position = persisted
	}
	wr, err := i.st.WriteBatch(ctx, b.build(position))
	if err != nil {
		return persisted, fmt.Errorf("write batch: %w", err)
	}
	if wr.SkippedSuppressed > 0 {
		skipped[ReasonSuppressed] = wr.SkippedSuppressed
	}

	res.Pages++
	res.Lines += len(entries)
	res.Inserted += wr.Inserted
	for reason, n := range skipped {
		res.Skipped[reason] += n
	}
	for reason, n := range dropped {
		res.Dropped[reason] += n
	}
	i.log.Info("ingestion page stored",
		"lines", len(entries),
		"inserted", wr.Inserted,
		"skipped", skipped,
		"dropped", dropped,
		"cursor_age", now.Sub(position))
	return position, nil
}

// sessionAddresses returns the address of each session of the lines. It is the address of the
// session's first line in the page that carries one. The other sessions are looked up in the store
// with one call.
func (i *Ingester) sessionAddresses(ctx context.Context, lines []parsedLine) (map[string]netip.Addr, error) {
	addrs := make(map[string]netip.Addr)
	for _, p := range lines {
		if !p.event.IP.IsValid() {
			continue
		}
		if _, ok := addrs[p.event.SessionID]; !ok {
			addrs[p.event.SessionID] = p.event.IP
		}
	}

	var unknown []string
	asked := make(map[string]bool)
	for _, p := range lines {
		id := p.event.SessionID
		if _, ok := addrs[id]; ok || asked[id] {
			continue
		}
		asked[id] = true
		unknown = append(unknown, id)
	}
	if len(unknown) == 0 {
		return addrs, nil
	}
	stored, err := i.st.SessionAddresses(ctx, unknown)
	if err != nil {
		return nil, fmt.Errorf("read session addresses: %w", err)
	}
	for id, ip := range stored {
		if ip.IsValid() {
			addrs[id] = ip
		}
	}
	return addrs, nil
}

// checkBehind logs the behind alert once when the stored position is older than BehindAlert. It
// logs nothing more until the position has caught up.
func (i *Ingester) checkBehind(age time.Duration) {
	if age <= i.opts.BehindAlert {
		i.behind = false
		return
	}
	if i.behind {
		return
	}
	i.behind = true
	i.log.Error("ingestion is more than one hour behind", slog.Duration("cursor_age", age))
}

// Run runs cycles until ctx is done. It runs the next cycle at once while lines are pending,
// waits Interval after an idle cycle, and waits a backoff after a failed one.
func (i *Ingester) Run(ctx context.Context) error {
	failures := 0
	for ctx.Err() == nil {
		res, err := i.Cycle(ctx)
		var wait time.Duration
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return nil
			}
			failures++
			wait = backoff(i.opts.Interval, i.opts.MaxBackoff, failures)
			i.log.Error("ingestion cycle failed", "error", err, "retry_in", wait)
		case res.MorePending:
			failures = 0
		default:
			failures = 0
			wait = i.opts.Interval
		}
		if wait == 0 {
			continue
		}
		select {
		case <-ctx.Done():
		case <-i.opts.Clock.After(wait):
		}
	}
	return nil
}

// backoff returns base doubled once per failure after the first, capped at limit.
func backoff(base, limit time.Duration, failures int) time.Duration {
	d := base
	for n := 1; n < failures && d < limit; n++ {
		d *= 2
	}
	if d > limit {
		d = limit
	}
	return d
}

// newestTime returns the latest timestamp of a non-empty page.
func newestTime(entries []loki.Entry) time.Time {
	newest := entries[0].Time
	for _, e := range entries[1:] {
		if e.Time.After(newest) {
			newest = e.Time
		}
	}
	return newest
}

// batchBuilder collects the records of one page.
type batchBuilder struct {
	events    []store.Event
	sessions  []store.SessionUpdate
	bySession map[string]int
	geo       map[netip.Addr]store.Geo
}

func newBatchBuilder() *batchBuilder {
	return &batchBuilder{bySession: map[string]int{}, geo: map[netip.Addr]store.Geo{}}
}

// add folds one accepted line into the page: its event, its session update and its geo data. A
// line without an address takes the address of its session from addrs. When the session has none,
// add stores nothing and returns false.
func (b *batchBuilder) add(p parsedLine, addrs map[string]netip.Addr) bool {
	ev := p.event
	if !ev.IP.IsValid() {
		ip, ok := addrs[ev.SessionID]
		if !ok {
			return false
		}
		ev.IP = ip
	}
	b.events = append(b.events, ev)

	idx, ok := b.bySession[ev.SessionID]
	if !ok {
		b.sessions = append(b.sessions, store.SessionUpdate{SessionID: ev.SessionID, IP: ev.IP, StartedAt: ev.Time})
		idx = len(b.sessions) - 1
		b.bySession[ev.SessionID] = idx
	}
	s := &b.sessions[idx]
	if ev.Time.Before(s.StartedAt) {
		s.StartedAt = ev.Time
	}
	if p.stage > s.Stage {
		s.Stage = p.stage
	}
	// Lines arrive in time order, so a later non-empty value replaces an earlier one.
	if p.session.intent != nil {
		s.Intent = p.session.intent
	}
	if p.session.protocolVersion != nil {
		s.ProtocolVersion = p.session.protocolVersion
	}
	if p.session.serverAddress != nil {
		s.ServerAddress = p.session.serverAddress
	}
	if p.session.username != nil {
		s.Username = p.session.username
	}
	if p.session.brand != nil {
		s.Brand = p.session.brand
	}
	if p.session.clientUUID != nil {
		// The kind belongs to the UUID of its line, so both are replaced together.
		s.ClientUUID = p.session.clientUUID
		s.ClientUUIDKind = p.session.clientUUIDKind
	}
	if p.session.endedAt != nil {
		s.EndedAt = p.session.endedAt
		s.DurationMs = p.session.durationMs
		// A disconnect without a valid byte count keeps the bytes that an earlier line stored.
		if p.session.bytesIn != nil {
			s.BytesIn = p.session.bytesIn
		}
		if p.session.bytesOut != nil {
			s.BytesOut = p.session.bytesOut
		}
	}

	if p.geo != nil {
		g := b.geo[ev.IP]
		if p.geo.Country != nil {
			g.Country = p.geo.Country
		}
		if p.geo.ASN != nil {
			g.ASN = p.geo.ASN
		}
		if p.geo.ASOrg != nil {
			g.ASOrg = p.geo.ASOrg
		}
		b.geo[ev.IP] = g
	}
	return true
}

// locate looks up the approximate location of each address of the page, once per address. An address
// without an entry gets the build time of the database and no coordinates.
func (b *batchBuilder) locate(loc geo.Locator) {
	built := loc.BuildTime().UTC()
	seen := make(map[netip.Addr]bool, len(b.events))
	for _, ev := range b.events {
		if seen[ev.IP] {
			continue
		}
		seen[ev.IP] = true
		g := b.geo[ev.IP]
		g.CoordsBuiltAt = &built
		g.Coords = nil
		if lat, lon, ok := loc.Lookup(ev.IP); ok {
			g.Coords = &store.Coordinates{Lat: lat, Lon: lon}
		}
		b.geo[ev.IP] = g
	}
}

// build returns the batch of the page with the given position.
func (b *batchBuilder) build(cursor time.Time) store.Batch {
	return store.Batch{Events: b.events, Sessions: b.sessions, Geo: b.geo, Cursor: cursor}
}
