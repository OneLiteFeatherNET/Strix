// Package migrate applies the embedded SQL migrations of the Strix schema to PostgreSQL.
//
// Migration files are named NNNN_description.sql and are applied in ascending version order. Each
// file runs in its own transaction that holds a fixed advisory lock, so several runners that start
// together apply every migration exactly once. A database that records a version newer than the
// highest version embedded in this binary is refused before anything is applied.
package migrate

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// lockKey is the fixed advisory lock that serialises migration runners: the ASCII bytes of "Strix"
// followed by 0x01. The PostgreSQL store uses a different key for its leader lock.
const lockKey int64 = 0x537472697801

// createTableSQL creates the table that records applied versions. It runs under lockKey, so two
// runners never create it at the same time.
const createTableSQL = `CREATE TABLE IF NOT EXISTS schema_migrations (
  version    integer PRIMARY KEY,
  applied_at timestamptz NOT NULL DEFAULT now()
)`

type migration struct {
	version int
	name    string
	sql     string
}

// LatestVersion returns the highest migration version embedded in the binary.
func LatestVersion() (int, error) {
	ms, err := load()
	if err != nil {
		return 0, err
	}
	return ms[len(ms)-1].version, nil
}

// Up applies every embedded migration that the database does not record yet. It is safe to call
// from several runners at once and safe to call again: a fully migrated database changes nothing.
// It returns an error, and applies nothing, when the database records a version newer than the
// highest embedded version.
func Up(ctx context.Context, pool *pgxpool.Pool) error {
	ms, err := load()
	if err != nil {
		return err
	}
	if err := refuseNewerDatabase(ctx, pool, ms[len(ms)-1].version); err != nil {
		return err
	}
	for _, m := range ms {
		if err := applyOne(ctx, pool, m); err != nil {
			return fmt.Errorf("apply migration %04d: %w", m.version, err)
		}
	}
	return nil
}

// Versions returns the migration versions recorded in the database in ascending order. It returns
// nil when the schema_migrations table does not exist yet.
func Versions(ctx context.Context, pool *pgxpool.Pool) ([]int, error) {
	var table *string
	if err := pool.QueryRow(ctx, "SELECT to_regclass('schema_migrations')::text").Scan(&table); err != nil {
		return nil, fmt.Errorf("look up schema_migrations: %w", err)
	}
	if table == nil {
		return nil, nil
	}
	rows, err := pool.Query(ctx, "SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	defer rows.Close()
	var versions []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan schema_migrations: %w", err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	return versions, nil
}

// refuseNewerDatabase creates the version table if needed and returns an error that names the
// versions when the database records one above latest. It holds lockKey for the check, so it
// serialises with the runners that apply migrations.
func refuseNewerDatabase(ctx context.Context, pool *pgxpool.Pool, latest int) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin schema check: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", lockKey); err != nil {
		return fmt.Errorf("lock schema check: %w", err)
	}
	if _, err := tx.Exec(ctx, createTableSQL); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	rows, err := tx.Query(ctx, "SELECT version FROM schema_migrations WHERE version > $1 ORDER BY version", latest)
	if err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	var newer []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return fmt.Errorf("scan schema_migrations: %w", err)
		}
		newer = append(newer, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	if len(newer) > 0 {
		return fmt.Errorf("database schema is newer than this binary: it records versions %v, "+
			"the highest version this binary knows is %d", newer, latest)
	}
	return tx.Commit(ctx)
}

// applyOne runs one migration in its own transaction under lockKey. If another runner recorded the
// version first, it commits without running the SQL.
func applyOne(ctx context.Context, pool *pgxpool.Pool, m migration) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", lockKey); err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	var recorded bool
	err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)", m.version).Scan(&recorded)
	if err != nil {
		return fmt.Errorf("check version: %w", err)
	}
	if recorded {
		return tx.Commit(ctx)
	}
	// Without arguments pgx sends the file as a simple query, so it may hold several statements.
	if _, err := tx.Exec(ctx, m.sql); err != nil {
		return fmt.Errorf("run %s: %w", m.name, err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", m.version); err != nil {
		return fmt.Errorf("record %s: %w", m.name, err)
	}
	return tx.Commit(ctx)
}

// load reads and validates the embedded migrations, sorted by version.
func load() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}
	var ms []migration
	for _, e := range entries {
		if e.IsDir() {
			return nil, fmt.Errorf("unexpected directory in migrations: %s", e.Name())
		}
		version, err := parseName(e.Name())
		if err != nil {
			return nil, err
		}
		body, err := fs.ReadFile(migrationFiles, path.Join("migrations", e.Name()))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", e.Name(), err)
		}
		ms = append(ms, migration{version: version, name: e.Name(), sql: string(body)})
	}
	if len(ms) == 0 {
		return nil, errors.New("no migrations are embedded")
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].version < ms[j].version })
	for i := 1; i < len(ms); i++ {
		if ms[i].version == ms[i-1].version {
			return nil, fmt.Errorf("duplicate migration version %d: %s and %s", ms[i].version, ms[i-1].name, ms[i].name)
		}
	}
	return ms, nil
}

// parseName returns the version of a migration file named NNNN_description.sql. The version is four
// digits and at least 1; the description holds lower case letters, digits and underscores.
func parseName(name string) (int, error) {
	base, ok := strings.CutSuffix(name, ".sql")
	if !ok {
		return 0, fmt.Errorf("migration %q: name must end in .sql", name)
	}
	prefix, desc, ok := strings.Cut(base, "_")
	if !ok || desc == "" {
		return 0, fmt.Errorf("migration %q: name must be NNNN_description.sql", name)
	}
	if len(prefix) != 4 {
		return 0, fmt.Errorf("migration %q: version must have four digits", name)
	}
	for _, r := range prefix {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("migration %q: version must have four digits", name)
		}
	}
	for _, r := range desc {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return 0, fmt.Errorf("migration %q: description must use lower case letters, digits and underscores", name)
		}
	}
	version, err := strconv.Atoi(prefix)
	if err != nil {
		return 0, fmt.Errorf("migration %q: %w", name, err)
	}
	if version < 1 {
		return 0, fmt.Errorf("migration %q: version must be at least 1", name)
	}
	return version, nil
}
