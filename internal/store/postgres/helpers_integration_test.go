//go:build integration

package postgres

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/netip"
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/store/migrate"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// startServer starts a PostgreSQL 17 container for the calling test and returns the connection string
// of its default database. The container is terminated when the test ends.
func startServer(t *testing.T) string {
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

// newDatabase creates an empty database with a random name on the server of dsn, applies the
// migrations and returns a pool on it. The pool is closed when the test ends.
func newDatabase(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("random database name: %v", err)
	}
	name := "strix_" + hex.EncodeToString(suffix[:])

	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to server: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		admin.Close(ctx)
		t.Fatalf("create database: %v", err)
	}
	admin.Close(ctx)

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse connection string: %v", err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := migrate.Up(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pool
}

// fixture is a migrated database with a Store on it, owned by one test.
type fixture struct {
	dsn  string
	pool *pgxpool.Pool
	st   *Store
}

// newFixture starts a server for the test and returns a fresh, migrated database.
func newFixture(t *testing.T) fixture {
	t.Helper()
	dsn := startServer(t)
	pool := newDatabase(t, dsn)
	return fixture{dsn: dsn, pool: pool, st: New(pool)}
}

// sessionID returns a canonical UUID for test session i.
func sessionID(i int) string {
	return fmt.Sprintf("9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f6071%02x", i)
}

// addr returns the test address 203.0.113.i.
func addr(i int) netip.Addr {
	return netip.MustParseAddr(fmt.Sprintf("203.0.113.%d", i))
}

// suppressDirectly inserts an address into suppressed_ips without deleting its rows, so that a test
// can check that the read queries exclude it on their own.
func suppressDirectly(t *testing.T, f fixture, ip netip.Addr) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), "INSERT INTO suppressed_ips (ip, reason) VALUES ($1, 'test')", ip); err != nil {
		t.Fatalf("insert suppressed address: %v", err)
	}
}
