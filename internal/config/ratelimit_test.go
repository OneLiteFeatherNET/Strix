package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rateLimitEnv returns validEnv plus a complete firewall configuration.
func rateLimitEnv() map[string]string {
	env := validEnv()
	env["STRIX_OPNSENSE_URL"] = "https://10.200.2.1:443"
	env["STRIX_OPNSENSE_API_KEY"] = "key-id-value"
	env["STRIX_OPNSENSE_API_SECRET"] = "secret-value-that-must-not-leak"
	return env
}

// caPEMFile writes a self-signed CA certificate into a temporary file and returns its path.
func caPEMFile(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRateLimitIsDisabledWithoutOPNsenseURL(t *testing.T) {
	cfg, err := loadEnv(validEnv())
	requireNoError(t, err)

	if cfg.RateLimit.Enabled {
		t.Error("rate limit enabled without STRIX_OPNSENSE_URL")
	}
}

func TestRateLimitNeedsNoCredentialsWhenDisabled(t *testing.T) {
	env := validEnv()
	env["STRIX_OPNSENSE_CA_FILE"] = ""
	_, err := loadEnv(env)
	requireNoError(t, err)
}

func TestRateLimitRequiresKeyWhenURLIsSet(t *testing.T) {
	env := rateLimitEnv()
	delete(env, "STRIX_OPNSENSE_API_KEY")

	requireConfigError(t, loadErr(t, env), "STRIX_OPNSENSE_API_KEY")
}

func TestRateLimitRequiresSecretWhenURLIsSetAndDoesNotEchoIt(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_API_SECRET"] = ""

	err := loadErr(t, env)
	requireConfigError(t, err, "STRIX_OPNSENSE_API_SECRET")
	if strings.Contains(err.Error(), "secret-value") {
		t.Errorf("error %q contains a secret", err)
	}
}

func TestRateLimitDefaultsAreTheDesignValues(t *testing.T) {
	cfg, err := loadEnv(rateLimitEnv())
	requireNoError(t, err)
	rl := cfg.RateLimit

	if !rl.Enabled {
		t.Fatal("rate limit disabled with a URL set")
	}
	if rl.Alias != "lanius_abuse" {
		t.Errorf("alias = %q, want lanius_abuse", rl.Alias)
	}
	if rl.PollInterval != time.Minute {
		t.Errorf("poll interval = %v, want 1m", rl.PollInterval)
	}
	if rl.InsecureSkipVerify {
		t.Error("insecure TLS on by default")
	}
	if rl.Policy.Lookback != 720*time.Hour {
		t.Errorf("lookback = %v, want 720h", rl.Policy.Lookback)
	}
	want := []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour, 168 * time.Hour, 720 * time.Hour}
	if len(rl.Policy.Durations) != len(want) {
		t.Fatalf("schedule = %v, want %v", rl.Policy.Durations, want)
	}
	for i := range want {
		if rl.Policy.Durations[i] != want[i] {
			t.Errorf("schedule[%d] = %v, want %v", i, rl.Policy.Durations[i], want[i])
		}
	}
	if cfg.LinkCapacityBitsPerSecond != 1000000000 {
		t.Errorf("link capacity = %d, want 1000000000", cfg.LinkCapacityBitsPerSecond)
	}
}

func TestRateLimitRejectsPollIntervalBelowTenSeconds(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_POLL_INTERVAL"] = "9s"
	requireConfigError(t, loadErr(t, env), "STRIX_OPNSENSE_POLL_INTERVAL")
}

func TestRateLimitAcceptsPollIntervalOfTenSeconds(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_POLL_INTERVAL"] = "10s"
	cfg, err := loadEnv(env)
	requireNoError(t, err)
	if cfg.RateLimit.PollInterval != 10*time.Second {
		t.Errorf("poll interval = %v, want 10s", cfg.RateLimit.PollInterval)
	}
}

func TestRateLimitRejectsMissingCAFileWithoutEchoingPath(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_CA_FILE"] = "/nonexistent/secret-dir/ca.pem"

	err := loadErr(t, env)
	requireConfigError(t, err, "STRIX_OPNSENSE_CA_FILE")
	if strings.Contains(err.Error(), "secret-dir") {
		t.Errorf("error %q echoes the path", err)
	}
}

func TestRateLimitRejectsUnparsableCAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_CA_FILE"] = path
	requireConfigError(t, loadErr(t, env), "STRIX_OPNSENSE_CA_FILE")
}

func TestRateLimitAcceptsCAFileWithCertificate(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_CA_FILE"] = caPEMFile(t)
	cfg, err := loadEnv(env)
	requireNoError(t, err)
	if cfg.RateLimit.CAFile == "" {
		t.Error("CA file not kept")
	}
}

func TestRateLimitInsecureFlagAcceptsOnlyTrueAndFalse(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_INSECURE_SKIP_VERIFY"] = "true"
	cfg, err := loadEnv(env)
	requireNoError(t, err)
	if !cfg.RateLimit.InsecureSkipVerify {
		t.Error("insecure flag true was not kept")
	}

	env["STRIX_OPNSENSE_INSECURE_SKIP_VERIFY"] = "yes"
	requireConfigError(t, loadErr(t, env), "STRIX_OPNSENSE_INSECURE_SKIP_VERIFY")
}

func TestRateLimitRejectsURLWithUserInfo(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_URL"] = "https://fw-user:fw-password@10.200.2.1:443"

	err := loadErr(t, env)
	requireConfigError(t, err, "STRIX_OPNSENSE_URL")
	if strings.Contains(err.Error(), "fw-password") {
		t.Errorf("error %q contains the password", err)
	}
}

func TestRateLimitRejectsURLWithoutHTTPS(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_URL"] = "http://10.200.2.1:80"
	requireConfigError(t, loadErr(t, env), "STRIX_OPNSENSE_URL")
}

func TestRateLimitRejectsAliasWithInvalidCharacters(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_OPNSENSE_ALIAS"] = "bad alias/../x"
	requireConfigError(t, loadErr(t, env), "STRIX_OPNSENSE_ALIAS")
}

func TestBanScheduleRejectsEmptyZeroNegativeAndInvalidEntries(t *testing.T) {
	for _, raw := range []string{"", "0s", "-1h", "1x", "1h,,2h", "1h,0", "1h,-2h"} {
		env := rateLimitEnv()
		env["STRIX_BAN_SCHEDULE"] = raw
		if raw == "" {
			// An empty value counts as missing and takes the default, so it is not an error.
			if _, err := loadEnv(env); err != nil {
				t.Errorf("empty schedule: %v, want the default", err)
			}
			continue
		}
		requireConfigError(t, loadErr(t, env), "STRIX_BAN_SCHEDULE")
	}
}

func TestBanScheduleParsesGoDurations(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_BAN_SCHEDULE"] = "30m,2h"
	cfg, err := loadEnv(env)
	requireNoError(t, err)
	if len(cfg.RateLimit.Policy.Durations) != 2 || cfg.RateLimit.Policy.Durations[0] != 30*time.Minute || cfg.RateLimit.Policy.Durations[1] != 2*time.Hour {
		t.Errorf("schedule = %v, want [30m 2h]", cfg.RateLimit.Policy.Durations)
	}
}

func TestBanLookbackRejectsNonPositiveValue(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_BAN_LOOKBACK"] = "0h"
	requireConfigError(t, loadErr(t, env), "STRIX_BAN_LOOKBACK")
}

func TestLinkCapacityRejectsNonPositiveValue(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_LINK_CAPACITY_BPS"] = "0"
	requireConfigError(t, loadErr(t, env), "STRIX_LINK_CAPACITY_BPS")
}

func TestLinkCapacityAcceptsPositiveValue(t *testing.T) {
	env := rateLimitEnv()
	env["STRIX_LINK_CAPACITY_BPS"] = "10000000000"
	cfg, err := loadEnv(env)
	requireNoError(t, err)
	if cfg.LinkCapacityBitsPerSecond != 10000000000 {
		t.Errorf("link capacity = %d, want 10000000000", cfg.LinkCapacityBitsPerSecond)
	}
}

// loadErr runs Load over env and returns its error, failing the test when there is none.
func loadErr(t *testing.T, env map[string]string) error {
	t.Helper()
	_, err := loadEnv(env)
	if err == nil {
		t.Fatal("Load() succeeded, want a configuration error")
	}
	return err
}

func TestLoadOperatorNeedsNoMimirOrLokiURL(t *testing.T) {
	env := map[string]string{
		"STRIX_DATABASE_URL": "postgres://strix_app:example-password@db.example.internal:5432/strix",
	}
	op, err := LoadOperator(lookupFrom(env))
	requireNoError(t, err)
	if op.RateLimit.Enabled || op.DatabaseURL == "" {
		t.Errorf("operator config = %+v, want a database URL and a disabled firewall", op)
	}
}

func TestLoadOperatorReadsTheFirewallWhenConfigured(t *testing.T) {
	op, err := LoadOperator(lookupFrom(rateLimitEnv()))
	requireNoError(t, err)
	if !op.RateLimit.Enabled || op.RateLimit.APISecret == "" {
		t.Errorf("operator firewall config = %+v, want enabled with credentials", op.RateLimit)
	}
}
