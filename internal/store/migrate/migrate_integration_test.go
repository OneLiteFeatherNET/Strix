//go:build integration

package migrate

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// startPostgres starts a PostgreSQL 17 container for the calling test and returns its connection
// string. The container is terminated when the test ends, so every test starts with an empty
// database.
func startPostgres(t *testing.T) string {
	t.Helper()
	ctx := t.Context()
	ctr, err := postgres.Run(ctx, "postgres:17-alpine",
		postgres.WithDatabase("strix"),
		postgres.WithUsername("strix"),
		postgres.WithPassword("strix"),
		postgres.BasicWaitStrategies(),
	)
	if ctr != nil {
		testcontainers.CleanupContainer(t, ctr)
	}
	if err != nil {
		t.Fatalf("start PostgreSQL container: %v", err)
	}
	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("connection string: %v", err)
	}
	return dsn
}

// newPool opens a pool on dsn and closes it when the test ends.
func newPool(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// expectedVersions returns the versions embedded in the binary, ascending.
func expectedVersions(t *testing.T) []int {
	t.Helper()
	ms, err := load()
	if err != nil {
		t.Fatalf("load embedded migrations: %v", err)
	}
	versions := make([]int, 0, len(ms))
	for _, m := range ms {
		versions = append(versions, m.version)
	}
	return versions
}

func TestUpAppliesEveryMigrationToEmptyDatabase(t *testing.T) {
	pool := newPool(t, startPostgres(t))

	if err := Up(t.Context(), pool); err != nil {
		t.Fatalf("Up on an empty database returned error: %v", err)
	}
	got, err := Versions(t.Context(), pool)
	if err != nil {
		t.Fatalf("Versions returned error: %v", err)
	}
	if want := expectedVersions(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("recorded versions = %v, want %v", got, want)
	}
}

func TestUpRunTwiceChangesNothing(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("first Up returned error: %v", err)
	}
	var before string
	if err := pool.QueryRow(ctx, "SELECT coalesce(string_agg(version::text || '@' || applied_at::text, ',' ORDER BY version), '') FROM schema_migrations").Scan(&before); err != nil {
		t.Fatalf("read applied_at after first run: %v", err)
	}

	if err := Up(ctx, pool); err != nil {
		t.Fatalf("second Up returned error: %v", err)
	}
	var after string
	if err := pool.QueryRow(ctx, "SELECT coalesce(string_agg(version::text || '@' || applied_at::text, ',' ORDER BY version), '') FROM schema_migrations").Scan(&after); err != nil {
		t.Fatalf("read applied_at after second run: %v", err)
	}
	if before != after {
		t.Fatalf("second run changed schema_migrations: before %q, after %q", before, after)
	}
}

func TestConcurrentRunnersRecordEachVersionOnce(t *testing.T) {
	dsn := startPostgres(t)
	const runners = 4
	pools := make([]*pgxpool.Pool, runners)
	for i := range pools {
		pools[i] = newPool(t, dsn)
	}

	start := make(chan struct{})
	errs := make(chan error, runners)
	var wg sync.WaitGroup
	for _, pool := range pools {
		wg.Add(1)
		go func(pool *pgxpool.Pool) {
			defer wg.Done()
			<-start
			errs <- Up(t.Context(), pool)
		}(pool)
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Up returned error: %v", err)
		}
	}
	got, err := Versions(t.Context(), pools[0])
	if err != nil {
		t.Fatalf("Versions returned error: %v", err)
	}
	if want := expectedVersions(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("recorded versions = %v, want exactly one row per version %v", got, want)
	}
}

func TestUpRefusesDatabaseWithNewerVersionBeforeApplyingAnything(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if _, err := pool.Exec(ctx, createTableSQL); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES (9999)"); err != nil {
		t.Fatalf("record newer version: %v", err)
	}

	err := Up(ctx, pool)
	if err == nil {
		t.Fatal("Up accepted a database that records version 9999")
	}
	if !strings.Contains(err.Error(), "9999") {
		t.Fatalf("error %q does not name the newer version 9999", err)
	}
	var table *string
	if err := pool.QueryRow(ctx, "SELECT to_regclass('bots')::text").Scan(&table); err != nil {
		t.Fatalf("look up bots: %v", err)
	}
	if table != nil {
		t.Fatal("Up created the bots table although it refused the database")
	}
}

func TestUpCreatesEveryIndexOfTheDesign(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	indexes := []string{
		"bots_last_seen_idx",
		"bots_first_seen_idx",
		"bots_sessions_idx",
		"sessions_ip_started_idx",
		"sessions_started_idx",
		"events_session_ts_idx",
		"events_ip_ts_idx",
		"events_ts_idx",
	}
	for _, name := range indexes {
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM pg_indexes WHERE schemaname = 'public' AND indexname = $1", name).Scan(&count); err != nil {
			t.Fatalf("look up index %s: %v", name, err)
		}
		if count != 1 {
			t.Errorf("index %s is missing after migration", name)
		}
	}
}

// TestUpCreatesTheAsnIndexOfTheBotGroups checks the index that the ASN group query and the asn filter
// of the bot list use: the group statement probes it once per group for the organisation name.
func TestUpCreatesTheAsnIndexOfTheBotGroups(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	var def string
	if err := pool.QueryRow(ctx, "SELECT indexdef FROM pg_indexes WHERE schemaname = 'public' AND indexname = 'bots_asn_idx'").Scan(&def); err != nil {
		t.Fatalf("read definition of bots_asn_idx: %v", err)
	}
	if !strings.Contains(def, "(asn, last_seen DESC, ip DESC)") {
		t.Errorf("bots_asn_idx is %q, want (asn, last_seen DESC, ip DESC)", def)
	}
}

func TestBotIndexesEndInIPDescendingToMatchKeysetOrder(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	for _, name := range []string{"bots_last_seen_idx", "bots_first_seen_idx", "bots_sessions_idx"} {
		var def string
		if err := pool.QueryRow(ctx, "SELECT indexdef FROM pg_indexes WHERE indexname = $1", name).Scan(&def); err != nil {
			t.Fatalf("read definition of %s: %v", name, err)
		}
		if !strings.Contains(def, "ip DESC") {
			t.Errorf("index %s is %q, want the ip column in DESC order", name, def)
		}
	}
}

// seedSession inserts one bot and one session that the event tests attach their events to.
func seedSession(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	steps := []string{
		`INSERT INTO bots (ip, first_seen, last_seen, sessions, max_stage) VALUES ('203.0.113.7', now(), now(), 1, 1)`,
		`INSERT INTO sessions (session_id, ip, started_at, stage) VALUES ('9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182', '203.0.113.7', now(), 1)`,
	}
	for _, s := range steps {
		if _, err := pool.Exec(ctx, s); err != nil {
			t.Fatalf("seed %q: %v", s, err)
		}
	}
}

const insertEventSQL = `INSERT INTO events (dedup_key, session_id, ip, ts, event)
VALUES ($1, '9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182', '203.0.113.7', now(), 'handshake')`

func TestEventsDedupKeyRejectsSecondRowWithSameKey(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	seedSession(t, pool)
	key := []byte{0x01, 0x02}
	if _, err := pool.Exec(ctx, insertEventSQL, key); err != nil {
		t.Fatalf("first insert failed: %v", err)
	}

	_, err := pool.Exec(ctx, insertEventSQL, key)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("second insert with the same dedup_key returned %v, want unique violation 23505", err)
	}
}

func TestEventsOnConflictDoNothingKeepsOneRowPerKey(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	seedSession(t, pool)
	key := []byte{0x01, 0x02}
	if _, err := pool.Exec(ctx, insertEventSQL, key); err != nil {
		t.Fatalf("first insert failed: %v", err)
	}

	tag, err := pool.Exec(ctx, insertEventSQL+` ON CONFLICT (dedup_key) DO NOTHING`, key)
	if err != nil {
		t.Fatalf("insert with ON CONFLICT DO NOTHING returned error: %v", err)
	}
	if tag.RowsAffected() != 0 {
		t.Fatalf("ON CONFLICT DO NOTHING affected %d rows, want 0", tag.RowsAffected())
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM events").Scan(&count); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if count != 1 {
		t.Fatalf("events has %d rows, want 1", count)
	}
}

// applyFileAndRecord runs one embedded-style migration file from the package directory and records
// its version, as Up does, so that a later Up applies only what comes after it.
func applyFileAndRecord(t *testing.T, pool *pgxpool.Pool, version int, file string) {
	t.Helper()
	sql, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	ctx := t.Context()
	if _, err := pool.Exec(ctx, string(sql)); err != nil {
		t.Fatalf("run %s: %v", file, err)
	}
	if _, err := pool.Exec(ctx, createTableSQL); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", version); err != nil {
		t.Fatalf("record version %d: %v", version, err)
	}
}

func TestUpAddsClientIdentityColumnsAndKeepsRowsWrittenBefore(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	applyFileAndRecord(t, pool, 1, "migrations/0001_init.sql")
	applyFileAndRecord(t, pool, 2, "migrations/0002_bot_groups.sql")
	seedSession(t, pool)

	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}

	var (
		stage      int16
		uuid, kind *string
	)
	err := pool.QueryRow(ctx, `SELECT stage, client_uuid::text, client_uuid_kind FROM sessions
WHERE session_id = '9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182'`).Scan(&stage, &uuid, &kind)
	if err != nil {
		t.Fatalf("read session written before the migration: %v", err)
	}
	if stage != 1 {
		t.Errorf("stage = %d, want 1 kept", stage)
	}
	if uuid != nil || kind != nil {
		t.Errorf("client UUID, kind = %v, %v; want NULL for a session written before the migration", uuid, kind)
	}
}

func TestSessionsRejectClientUUIDKindOtherThanOfflineOrOther(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	seedSession(t, pool)

	_, err := pool.Exec(ctx, `UPDATE sessions SET client_uuid = '1a2b3c4d-1111-4222-8333-444455556666', client_uuid_kind = 'mojang'`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("kind mojang returned %v, want check violation 23514", err)
	}
}

func TestSessionsRejectClientUUIDKindWithoutClientUUID(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	seedSession(t, pool)

	_, err := pool.Exec(ctx, `UPDATE sessions SET client_uuid_kind = 'offline'`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("kind without UUID returned %v, want check violation 23514", err)
	}
}

func TestSessionsStoreClientUUIDAsUUIDType(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	seedSession(t, pool)

	_, err := pool.Exec(ctx, `UPDATE sessions SET client_uuid = 'not-a-uuid'`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "22P02" {
		t.Fatalf("text value for client_uuid returned %v, want invalid text representation 22P02", err)
	}
}
