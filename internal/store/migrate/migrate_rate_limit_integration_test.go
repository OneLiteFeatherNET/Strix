//go:build integration

package migrate

import (
	"testing"
)

// The rate-limit and traffic migration (0004) on top of the earlier versions.

func TestUpAddsRateLimitAndTrafficColumnsAndKeepsRowsWrittenBefore(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	applyFileAndRecord(t, pool, 1, "migrations/0001_init.sql")
	applyFileAndRecord(t, pool, 2, "migrations/0002_bot_groups.sql")
	applyFileAndRecord(t, pool, 3, "migrations/0003_client_identity.sql")
	seedSession(t, pool)

	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}

	var stage int16
	var in, out *int64
	err := pool.QueryRow(ctx, `SELECT stage, bytes_in, bytes_out FROM sessions
WHERE session_id = '9f1c2e4a-6b7d-4c1e-8a2b-3d4e5f607182'`).Scan(&stage, &in, &out)
	if err != nil {
		t.Fatalf("read session written before the migration: %v", err)
	}
	if stage != 1 {
		t.Errorf("stage = %d, want 1 kept", stage)
	}
	if in != nil || out != nil {
		t.Errorf("session bytes = %v, %v; want NULL for a session written before the migration", in, out)
	}
	var botIn, botOut *int64
	if err := pool.QueryRow(ctx, `SELECT bytes_in, bytes_out FROM bots LIMIT 1`).Scan(&botIn, &botOut); err != nil {
		t.Fatalf("read bot written before the migration: %v", err)
	}
	if botIn != nil || botOut != nil {
		t.Errorf("bot bytes = %v, %v; want NULL", botIn, botOut)
	}
}

func TestOffensesAllowOnlyOneOpenRowPerAddress(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	const open = `INSERT INTO rate_limit_offenses (ip, detected_at, offense_number, ban_until)
VALUES ('203.0.113.7', now(), 1, now() + interval '1 hour')`

	if _, err := pool.Exec(ctx, open); err != nil {
		t.Fatalf("first open offense: %v", err)
	}
	if _, err := pool.Exec(ctx, open); err == nil {
		t.Error("a second open offense for one address was accepted")
	}
	if _, err := pool.Exec(ctx, `UPDATE rate_limit_offenses SET released_at = now(), released_by = 'expiry'`); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := pool.Exec(ctx, open); err != nil {
		t.Errorf("a new open offense next to a released one was rejected: %v", err)
	}
}

func TestOffenseChecksRejectReleaseBeforeDetectionAndBanNotAfterDetection(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	cases := map[string]string{
		"released before detection": `INSERT INTO rate_limit_offenses (ip, detected_at, offense_number, ban_until, released_at, released_by)
VALUES ('203.0.113.7', now(), 1, now() + interval '1 hour', now() - interval '1 minute', 'expiry')`,
		"ban not after detection": `INSERT INTO rate_limit_offenses (ip, detected_at, offense_number, ban_until)
VALUES ('203.0.113.8', now(), 1, now())`,
	}
	for name, stmt := range cases {
		if _, err := pool.Exec(ctx, stmt); err == nil {
			t.Errorf("%s: the row was accepted", name)
		}
	}
}

func TestOffenseReleasedByAcceptsOnlyExpiryManualOrNull(t *testing.T) {
	pool := newPool(t, startPostgres(t))
	ctx := t.Context()
	if err := Up(ctx, pool); err != nil {
		t.Fatalf("Up returned error: %v", err)
	}
	for ip, by := range map[string]string{"198.51.100.10": "expiry", "198.51.100.11": "manual"} {
		stmt := `INSERT INTO rate_limit_offenses (ip, detected_at, offense_number, ban_until, released_at, released_by)
VALUES ($1::inet, now() - interval '2 hours', 1, now() - interval '1 hour', now(), $2)`
		if _, err := pool.Exec(ctx, stmt, ip, by); err != nil {
			t.Errorf("released_by %q was rejected: %v", by, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO rate_limit_offenses (ip, detected_at, offense_number, ban_until, released_at, released_by)
VALUES ('198.51.100.9', now() - interval '2 hours', 1, now() - interval '1 hour', now(), 'operator')`); err == nil {
		t.Error("released_by operator was accepted")
	}
}
