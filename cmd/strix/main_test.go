package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/config"
)

// dbPassword is a secret inside a database URL that must never reach the log or the output.
const dbPassword = "hunter2-dsn-password"

// environment returns a lookup function over a fixed set of variables.
func environment(vars map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := vars[key]
		return value, ok
	}
}

// validEnvironment is a complete configuration with a loopback listener, so that a test that
// reaches the listener does not depend on the network.
func validEnvironment() map[string]string {
	return map[string]string{
		"STRIX_LISTEN":       "127.0.0.1:0",
		"STRIX_MIMIR_URL":    "http://mimir.invalid/prometheus",
		"STRIX_LOKI_URL":     "http://loki.invalid",
		"STRIX_DATABASE_URL": "postgres://strix:" + dbPassword + "@db.invalid/strix",
	}
}

// logger returns a JSON logger that writes to buf, as main builds it.
func logger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, nil))
}

func TestRunExitsWithOneWhenDatabaseURLIsMissing(t *testing.T) {
	vars := validEnvironment()
	delete(vars, "STRIX_DATABASE_URL")
	var logs, stdout bytes.Buffer

	code := run(context.Background(), logger(&logs), nil, environment(vars), &stdout)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(logs.String(), "STRIX_DATABASE_URL") {
		t.Errorf("log does not name the missing variable: %s", logs.String())
	}
}

func TestRunNeverLogsTheDatabaseURLOfAnInvalidConfiguration(t *testing.T) {
	vars := validEnvironment()
	vars["STRIX_DATABASE_URL"] = "mysql://strix:" + dbPassword + "@db.invalid/strix"
	var logs, stdout bytes.Buffer

	code := run(context.Background(), logger(&logs), nil, environment(vars), &stdout)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(logs.String(), "STRIX_DATABASE_URL") {
		t.Errorf("log does not name the invalid variable: %s", logs.String())
	}
	if strings.Contains(logs.String(), dbPassword) {
		t.Errorf("log carries the database password: %s", logs.String())
	}
}

func TestRunSuppressExitsWithOneForInvalidAddressWithoutTouchingTheStore(t *testing.T) {
	var logs, stdout bytes.Buffer

	code := run(context.Background(), logger(&logs), []string{"suppress", "203.0.113", "--reason", "x"},
		environment(validEnvironment()), &stdout)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing for a rejected command", stdout.String())
	}
	if strings.Contains(logs.String(), dbPassword) {
		t.Errorf("log carries the database password: %s", logs.String())
	}
}

func TestRunSuppressExitsWithOneWhenDatabaseURLIsMissing(t *testing.T) {
	vars := validEnvironment()
	delete(vars, "STRIX_DATABASE_URL")
	var logs, stdout bytes.Buffer

	code := run(context.Background(), logger(&logs), []string{"suppress", "203.0.113.7", "--reason", "x"},
		environment(vars), &stdout)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(logs.String(), "STRIX_DATABASE_URL") {
		t.Errorf("log does not name the missing variable: %s", logs.String())
	}
}

// insecureFirewallEnvironment is a valid configuration with the firewall enabled and certificate
// verification switched off.
func insecureFirewallEnvironment() map[string]string {
	vars := validEnvironment()
	vars["STRIX_OPNSENSE_URL"] = "https://10.200.2.1:443"
	vars["STRIX_OPNSENSE_API_KEY"] = "key-id-value"
	vars["STRIX_OPNSENSE_API_SECRET"] = "secret-value-never-logged"
	vars["STRIX_OPNSENSE_INSECURE_SKIP_VERIFY"] = "true"
	return vars
}

func TestStartupWarnsOnceWhenCertificateVerificationIsDisabled(t *testing.T) {
	var logs bytes.Buffer
	cfg, err := config.Load(environment(insecureFirewallEnvironment()))
	if err != nil {
		t.Fatalf("config: %v", err)
	}

	startupWarnings(logger(&logs), cfg)

	lines := strings.Count(logs.String(), `"level":"WARN"`)
	if lines != 1 {
		t.Errorf("warning lines = %d, want exactly one:\n%s", lines, logs.String())
	}
	if strings.Contains(logs.String(), "secret-value-never-logged") {
		t.Errorf("the startup warning carries the API secret:\n%s", logs.String())
	}
}

func TestStartupIsSilentWhenCertificateVerificationIsOn(t *testing.T) {
	var logs bytes.Buffer
	vars := insecureFirewallEnvironment()
	vars["STRIX_OPNSENSE_INSECURE_SKIP_VERIFY"] = "false"
	cfg, err := config.Load(environment(vars))
	if err != nil {
		t.Fatalf("config: %v", err)
	}

	startupWarnings(logger(&logs), cfg)

	if logs.Len() != 0 {
		t.Errorf("startup logged without need:\n%s", logs.String())
	}
}

func TestRunBanExitsWithOneWhenTheFirewallIsNotConfigured(t *testing.T) {
	var logs, stdout bytes.Buffer
	code := run(context.Background(), logger(&logs), []string{"ban", "198.51.100.9", "--duration", "1h"},
		environment(map[string]string{"STRIX_DATABASE_URL": "postgres://strix:" + dbPassword + "@db.invalid/strix"}), &stdout)

	if code != 1 {
		t.Errorf("exit code = %d, want 1 without the firewall configuration", code)
	}
	if strings.Contains(logs.String(), dbPassword) || stdout.Len() != 0 {
		t.Errorf("output leaked the database URL or printed something: %q / %q", logs.String(), stdout.String())
	}
}
