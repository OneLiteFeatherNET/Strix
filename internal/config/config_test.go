package config

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// lookupFrom returns a map-backed lookup. Every test builds its own map.
func lookupFrom(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, present := values[key]
		return value, present
	}
}

// validEnv returns a fresh environment in which every required setting is valid.
func validEnv() map[string]string {
	return map[string]string{
		"STRIX_MIMIR_URL":    "http://mimir-gateway.grafana.svc.cluster.local/prometheus",
		"STRIX_LOKI_URL":     "http://loki-gateway.grafana.svc.cluster.local",
		"STRIX_DATABASE_URL": "postgres://strix_app:example-password@db.example.internal:5432/strix",
	}
}

// loadEnv runs Load over env.
func loadEnv(env map[string]string) (Config, error) {
	return Load(lookupFrom(env))
}

// requireNoError fails the test when err is not nil.
func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
}

// requireConfigError asserts that err is a config.Error naming variable with a non-empty reason.
func requireConfigError(t *testing.T, err error, variable string) Error {
	t.Helper()
	if err == nil {
		t.Fatalf("Load() error = nil, want an error naming %s", variable)
	}
	var cfgErr Error
	if !errors.As(err, &cfgErr) {
		t.Fatalf("Load() error = %v (%T), want a config.Error naming %s", err, err, variable)
	}
	if cfgErr.Variable != variable {
		t.Fatalf("Load() error names %q, want %q", cfgErr.Variable, variable)
	}
	if cfgErr.Reason == "" {
		t.Fatalf("Load() error for %s has an empty reason", variable)
	}
	return cfgErr
}

func TestLoadUsesDefaultListenAddress(t *testing.T) {
	t.Parallel()
	cfg, err := loadEnv(validEnv())
	requireNoError(t, err)
	if cfg.Listen != ":8080" {
		t.Errorf("Listen = %q, want default %q when STRIX_LISTEN is absent", cfg.Listen, ":8080")
	}
}

func TestLoadUsesDefaultJob(t *testing.T) {
	t.Parallel()
	cfg, err := loadEnv(validEnv())
	requireNoError(t, err)
	if cfg.Job != "lanius" {
		t.Errorf("Job = %q, want default %q when STRIX_JOB is absent", cfg.Job, "lanius")
	}
}

func TestLoadUsesDefaultIngestInterval(t *testing.T) {
	t.Parallel()
	cfg, err := loadEnv(validEnv())
	requireNoError(t, err)
	if cfg.IngestInterval != 5*time.Second {
		t.Errorf("IngestInterval = %v, want default 5s when STRIX_INGEST_INTERVAL is absent", cfg.IngestInterval)
	}
}

func TestLoadLeavesAllowedOriginsEmptyWhenUnset(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		set   bool
		value string
	}{
		{name: "absent"},
		{name: "empty", set: true, value: ""},
		{name: "only separators", set: true, value: " , ,"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := validEnv()
			if tt.set {
				env["STRIX_ALLOWED_ORIGINS"] = tt.value
			}
			cfg, err := loadEnv(env)
			requireNoError(t, err)
			if len(cfg.AllowedOrigins) != 0 {
				t.Errorf("AllowedOrigins = %q, want none", cfg.AllowedOrigins)
			}
		})
	}
}

func TestLoadReturnsEveryFieldFromCompleteEnvironment(t *testing.T) {
	t.Parallel()
	env := validEnv()
	env["STRIX_LISTEN"] = ":9090"
	env["STRIX_JOB"] = "honeypot-1"
	env["STRIX_INGEST_INTERVAL"] = "45s"
	env["STRIX_ALLOWED_ORIGINS"] = "https://launchpad.example.org, http://localhost:3000"

	cfg, err := loadEnv(env)
	requireNoError(t, err)

	if cfg.Listen != ":9090" {
		t.Errorf("Listen = %q, want %q", cfg.Listen, ":9090")
	}
	if cfg.MimirURL == nil || cfg.MimirURL.String() != env["STRIX_MIMIR_URL"] {
		t.Errorf("MimirURL = %v, want %q", cfg.MimirURL, env["STRIX_MIMIR_URL"])
	}
	if cfg.LokiURL == nil || cfg.LokiURL.String() != env["STRIX_LOKI_URL"] {
		t.Errorf("LokiURL = %v, want %q", cfg.LokiURL, env["STRIX_LOKI_URL"])
	}
	if cfg.DatabaseURL != env["STRIX_DATABASE_URL"] {
		t.Errorf("DatabaseURL does not match STRIX_DATABASE_URL")
	}
	if cfg.Job != "honeypot-1" {
		t.Errorf("Job = %q, want %q", cfg.Job, "honeypot-1")
	}
	if cfg.IngestInterval != 45*time.Second {
		t.Errorf("IngestInterval = %v, want 45s", cfg.IngestInterval)
	}
	want := []string{"https://launchpad.example.org", "http://localhost:3000"}
	if !slices.Equal(cfg.AllowedOrigins, want) {
		t.Errorf("AllowedOrigins = %q, want %q", cfg.AllowedOrigins, want)
	}
}

func TestLoadRejectsMissingRequiredVariable(t *testing.T) {
	t.Parallel()
	variables := []string{"STRIX_MIMIR_URL", "STRIX_LOKI_URL", "STRIX_DATABASE_URL"}
	for _, variable := range variables {
		t.Run(variable, func(t *testing.T) {
			env := validEnv()
			delete(env, variable)
			_, err := loadEnv(env)
			requireConfigError(t, err, variable)
		})
	}
}

func TestLoadRejectsEmptyRequiredVariable(t *testing.T) {
	t.Parallel()
	variables := []string{"STRIX_MIMIR_URL", "STRIX_LOKI_URL", "STRIX_DATABASE_URL"}
	for _, variable := range variables {
		t.Run(variable, func(t *testing.T) {
			env := validEnv()
			env[variable] = ""
			_, err := loadEnv(env)
			requireConfigError(t, err, variable)
		})
	}
}

func TestLoadAcceptsAbsoluteHTTPURLs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		mimir string
		loki  string
	}{
		{name: "https", mimir: "https://mimir.example.org/prometheus", loki: "https://loki.example.org"},
		{name: "http with port", mimir: "http://mimir-gateway.grafana.svc.cluster.local/prometheus", loki: "http://loki-gateway.grafana.svc.cluster.local:3100"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := validEnv()
			env["STRIX_MIMIR_URL"] = tt.mimir
			env["STRIX_LOKI_URL"] = tt.loki
			cfg, err := loadEnv(env)
			requireNoError(t, err)
			if cfg.MimirURL == nil || cfg.MimirURL.String() != tt.mimir {
				t.Errorf("MimirURL = %v, want %q", cfg.MimirURL, tt.mimir)
			}
			if cfg.LokiURL == nil || cfg.LokiURL.String() != tt.loki {
				t.Errorf("LokiURL = %v, want %q", cfg.LokiURL, tt.loki)
			}
		})
	}
}

func TestLoadRejectsURLWithoutSchemeOrHost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		variable string
		value    string
	}{
		{name: "mimir without scheme", variable: "STRIX_MIMIR_URL", value: "mimir-gateway.grafana.svc.cluster.local/prometheus"},
		{name: "mimir protocol-relative", variable: "STRIX_MIMIR_URL", value: "//mimir-gateway.grafana.svc.cluster.local/prometheus"},
		{name: "mimir without host", variable: "STRIX_MIMIR_URL", value: "http:///prometheus"},
		{name: "mimir scheme only", variable: "STRIX_MIMIR_URL", value: "http://"},
		{name: "mimir with ftp scheme", variable: "STRIX_MIMIR_URL", value: "ftp://mimir-gateway.grafana.svc.cluster.local"},
		{name: "loki without scheme", variable: "STRIX_LOKI_URL", value: "loki-gateway.grafana.svc.cluster.local"},
		{name: "loki port without host", variable: "STRIX_LOKI_URL", value: "https://:3100"},
		{name: "loki opaque", variable: "STRIX_LOKI_URL", value: "mailto:ops@example.org"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := validEnv()
			env[tt.variable] = tt.value
			_, err := loadEnv(env)
			requireConfigError(t, err, tt.variable)
		})
	}
}

func TestLoadAcceptsPostgresAndPostgresqlSchemes(t *testing.T) {
	t.Parallel()
	values := []string{
		"postgres://strix@db.example.internal/strix",
		"postgresql://strix@db.example.internal:5432/strix",
	}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_DATABASE_URL"] = value
			cfg, err := loadEnv(env)
			requireNoError(t, err)
			if cfg.DatabaseURL != value {
				t.Errorf("DatabaseURL does not match the configured value")
			}
		})
	}
}

func TestLoadRejectsDatabaseURLWithoutPostgresSchemeOrHost(t *testing.T) {
	t.Parallel()
	values := []string{
		"mysql://strix_app:example-password@db.example.internal:3306/strix",
		"http://db.example.internal/strix",
		"postgres:///strix",
		"postgres://:5432/strix",
		"db.example.internal:5432/strix",
	}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_DATABASE_URL"] = value
			_, err := loadEnv(env)
			requireConfigError(t, err, "STRIX_DATABASE_URL")
		})
	}
}

func TestLoadRejectsIngestIntervalBelowTwoSeconds(t *testing.T) {
	t.Parallel()
	values := []string{"0s", "1s", "1999ms", "-30s"}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_INGEST_INTERVAL"] = value
			_, err := loadEnv(env)
			requireConfigError(t, err, "STRIX_INGEST_INTERVAL")
		})
	}
}

func TestLoadRejectsIngestIntervalAboveSixtySeconds(t *testing.T) {
	t.Parallel()
	values := []string{"61s", "5m"}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_INGEST_INTERVAL"] = value
			_, err := loadEnv(env)
			requireConfigError(t, err, "STRIX_INGEST_INTERVAL")
		})
	}
}

func TestLoadAcceptsIngestIntervalFromTwoToSixtySeconds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		value string
		want  time.Duration
	}{
		{value: "2s", want: 2 * time.Second},
		{value: "5s", want: 5 * time.Second},
		{value: "60s", want: 60 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_INGEST_INTERVAL"] = tt.value
			cfg, err := loadEnv(env)
			requireNoError(t, err)
			if cfg.IngestInterval != tt.want {
				t.Errorf("IngestInterval = %v, want %v", cfg.IngestInterval, tt.want)
			}
		})
	}
}

func TestLoadUsesDefaultStreamLimits(t *testing.T) {
	t.Parallel()
	cfg, err := loadEnv(validEnv())
	requireNoError(t, err)
	if cfg.StreamMax != 500 {
		t.Errorf("StreamMax = %d, want default 500", cfg.StreamMax)
	}
	if cfg.StreamMaxPerIP != 4 {
		t.Errorf("StreamMaxPerIP = %d, want default 4", cfg.StreamMaxPerIP)
	}
}

func TestLoadAcceptsPositiveStreamLimits(t *testing.T) {
	t.Parallel()
	env := validEnv()
	env["STRIX_STREAM_MAX"] = "1000"
	env["STRIX_STREAM_MAX_PER_IP"] = "8"
	cfg, err := loadEnv(env)
	requireNoError(t, err)
	if cfg.StreamMax != 1000 || cfg.StreamMaxPerIP != 8 {
		t.Errorf("StreamMax, StreamMaxPerIP = %d, %d; want 1000, 8", cfg.StreamMax, cfg.StreamMaxPerIP)
	}
}

func TestLoadRejectsStreamLimitsBelowOne(t *testing.T) {
	t.Parallel()
	tests := []struct {
		variable string
		value    string
	}{
		{"STRIX_STREAM_MAX", "0"},
		{"STRIX_STREAM_MAX", "-1"},
		{"STRIX_STREAM_MAX", "many"},
		{"STRIX_STREAM_MAX_PER_IP", "0"},
		{"STRIX_STREAM_MAX_PER_IP", "2.5"},
	}
	for _, tt := range tests {
		t.Run(tt.variable+"="+tt.value, func(t *testing.T) {
			env := validEnv()
			env[tt.variable] = tt.value
			_, err := loadEnv(env)
			requireConfigError(t, err, tt.variable)
		})
	}
}

func TestLoadUsesDefaultTrustedProxies(t *testing.T) {
	t.Parallel()
	cfg, err := loadEnv(validEnv())
	requireNoError(t, err)
	var got []string
	for _, p := range cfg.TrustedProxies {
		got = append(got, p.String())
	}
	want := []string{"127.0.0.0/8", "::1/128", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}
	if !slices.Equal(got, want) {
		t.Errorf("TrustedProxies = %q, want the loopback and private ranges %q", got, want)
	}
}

func TestLoadParsesTrustedProxyList(t *testing.T) {
	t.Parallel()
	env := validEnv()
	env["STRIX_TRUSTED_PROXIES"] = " 10.42.0.0/16 , 2001:db8::/32,"
	cfg, err := loadEnv(env)
	requireNoError(t, err)
	var got []string
	for _, p := range cfg.TrustedProxies {
		got = append(got, p.String())
	}
	if want := []string{"10.42.0.0/16", "2001:db8::/32"}; !slices.Equal(got, want) {
		t.Errorf("TrustedProxies = %q, want %q", got, want)
	}
}

func TestLoadRejectsTrustedProxyThatIsNotACIDR(t *testing.T) {
	t.Parallel()
	values := []string{"10.42.0.1", "10.42.0.0/33", "cluster.local"}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_TRUSTED_PROXIES"] = "10.0.0.0/8," + value
			_, err := loadEnv(env)
			requireConfigError(t, err, "STRIX_TRUSTED_PROXIES")
		})
	}
}

func TestLoadRejectsUnparsableIngestInterval(t *testing.T) {
	t.Parallel()
	values := []string{"30", "soon", "30 seconds"}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_INGEST_INTERVAL"] = value
			_, err := loadEnv(env)
			requireConfigError(t, err, "STRIX_INGEST_INTERVAL")
		})
	}
}

func TestLoadSplitsAndTrimsAllowedOrigins(t *testing.T) {
	t.Parallel()
	env := validEnv()
	env["STRIX_ALLOWED_ORIGINS"] = " https://launchpad.example.org ,http://localhost:3000,,  https://strix.example.org:8443 "
	cfg, err := loadEnv(env)
	requireNoError(t, err)
	want := []string{"https://launchpad.example.org", "http://localhost:3000", "https://strix.example.org:8443"}
	if !slices.Equal(cfg.AllowedOrigins, want) {
		t.Errorf("AllowedOrigins = %q, want %q", cfg.AllowedOrigins, want)
	}
}

func TestLoadRejectsAllowedOriginWithPath(t *testing.T) {
	t.Parallel()
	values := []string{
		"https://launchpad.example.org/",
		"https://launchpad.example.org/threat-landscape",
		"https://launchpad.example.org/a/b",
		"https://ok.example.org, https://launchpad.example.org/",
	}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_ALLOWED_ORIGINS"] = value
			_, err := loadEnv(env)
			requireConfigError(t, err, "STRIX_ALLOWED_ORIGINS")
		})
	}
}

func TestLoadRejectsAllowedOriginWithoutSchemeOrHost(t *testing.T) {
	t.Parallel()
	values := []string{
		"ftp://launchpad.example.org",
		"launchpad.example.org",
		"https://",
		"https://launchpad.example.org?x=1",
		"https://launchpad.example.org#top",
		"https://user@launchpad.example.org",
	}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_ALLOWED_ORIGINS"] = value
			_, err := loadEnv(env)
			requireConfigError(t, err, "STRIX_ALLOWED_ORIGINS")
		})
	}
}

func TestLoadRejectsJobWithInvalidCharacters(t *testing.T) {
	t.Parallel()
	values := []string{
		"lanius honeypot",
		"lanius,other",
		`lanius"`,
		"lanius}",
		"lanius/../etc",
		"läñius",
		"lanius\n",
		strings.Repeat("a", 65),
	}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_JOB"] = value
			_, err := loadEnv(env)
			requireConfigError(t, err, "STRIX_JOB")
		})
	}
}

func TestLoadAcceptsJobWithAllowedCharacters(t *testing.T) {
	t.Parallel()
	values := []string{"lanius", "honeypot-eu_1.2", strings.Repeat("a", 64)}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			env := validEnv()
			env["STRIX_JOB"] = value
			cfg, err := loadEnv(env)
			requireNoError(t, err)
			if cfg.Job != value {
				t.Errorf("Job = %q, want %q", cfg.Job, value)
			}
		})
	}
}

func TestLoadErrorMessageNamesVariable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		mutate   func(env map[string]string)
		variable string
	}{
		{name: "missing mimir", variable: "STRIX_MIMIR_URL", mutate: func(env map[string]string) { delete(env, "STRIX_MIMIR_URL") }},
		{name: "empty loki", variable: "STRIX_LOKI_URL", mutate: func(env map[string]string) { env["STRIX_LOKI_URL"] = "" }},
		{name: "loki without scheme", variable: "STRIX_LOKI_URL", mutate: func(env map[string]string) { env["STRIX_LOKI_URL"] = "loki.example.internal" }},
		{name: "interval too short", variable: "STRIX_INGEST_INTERVAL", mutate: func(env map[string]string) { env["STRIX_INGEST_INTERVAL"] = "1s" }},
		{name: "interval unparsable", variable: "STRIX_INGEST_INTERVAL", mutate: func(env map[string]string) { env["STRIX_INGEST_INTERVAL"] = "soon" }},
		{name: "origin with path", variable: "STRIX_ALLOWED_ORIGINS", mutate: func(env map[string]string) { env["STRIX_ALLOWED_ORIGINS"] = "https://a.example.org/" }},
		{name: "job invalid", variable: "STRIX_JOB", mutate: func(env map[string]string) { env["STRIX_JOB"] = "bad job" }},
		{name: "database scheme", variable: "STRIX_DATABASE_URL", mutate: func(env map[string]string) { env["STRIX_DATABASE_URL"] = "mysql://db.example.internal/strix" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := validEnv()
			tt.mutate(env)
			_, err := loadEnv(env)
			requireConfigError(t, err, tt.variable)
			wantPrefix := "config: " + tt.variable + ": "
			if !strings.HasPrefix(err.Error(), wantPrefix) {
				t.Errorf("error message = %q, want prefix %q", err.Error(), wantPrefix)
			}
		})
	}
}

func TestErrorMessageFormat(t *testing.T) {
	t.Parallel()
	err := Error{Variable: "STRIX_JOB", Reason: "must be 1 to 64 characters"}
	want := "config: STRIX_JOB: must be 1 to 64 characters"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestDatabaseURLErrorLeaksNoPartOfValue(t *testing.T) {
	t.Parallel()
	const (
		marker = "pw-marker-7f3a9c"
		user   = "svc_writer"
		host   = "db.example.internal"
	)
	values := []string{
		"mysql://" + user + ":" + marker + "@" + host + ":3306/strix",
		"postgres://" + user + ":" + marker + "@[" + host + ":5432/strix",
		"postgres:///strix?password=" + marker + "&host=" + host,
		"postgres://" + user + ":" + marker + "@:5432/strix",
	}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			checkNoLeak := func(label string, err error) {
				t.Helper()
				if err == nil {
					t.Fatalf("%s: error = nil, want an error for an invalid database URL", label)
				}
				message := err.Error()
				for _, secret := range []string{value, marker, user, host} {
					if strings.Contains(message, secret) {
						t.Errorf("%s: error message %q contains %q from STRIX_DATABASE_URL", label, message, secret)
					}
				}
			}

			_, errDirect := LoadDatabaseURL(lookupFrom(map[string]string{"STRIX_DATABASE_URL": value}))
			checkNoLeak("LoadDatabaseURL", errDirect)

			env := validEnv()
			env["STRIX_DATABASE_URL"] = value
			_, errLoad := loadEnv(env)
			checkNoLeak("Load", errLoad)
		})
	}
}

func TestLoadDatabaseURLReturnsValidValue(t *testing.T) {
	t.Parallel()
	const value = "postgres://strix_app:example-password@db.example.internal:5432/strix"
	got, err := LoadDatabaseURL(lookupFrom(map[string]string{"STRIX_DATABASE_URL": value}))
	if err != nil {
		t.Fatalf("LoadDatabaseURL() error = %v, want nil", err)
	}
	if got != value {
		t.Errorf("LoadDatabaseURL() returned a different value than configured")
	}
}

func TestLoadDatabaseURLRejectsMissingOrEmptyValue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
	}{
		{name: "absent", env: map[string]string{}},
		{name: "empty", env: map[string]string{"STRIX_DATABASE_URL": ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadDatabaseURL(lookupFrom(tt.env))
			if err == nil {
				t.Fatalf("LoadDatabaseURL() error = nil, want an error naming STRIX_DATABASE_URL")
			}
			var cfgErr Error
			if !errors.As(err, &cfgErr) || cfgErr.Variable != "STRIX_DATABASE_URL" {
				t.Errorf("LoadDatabaseURL() error = %v, want a config.Error naming STRIX_DATABASE_URL", err)
			}
		})
	}
}

func TestLoadDatabaseURLIgnoresOtherVariables(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"STRIX_DATABASE_URL":    "postgres://strix_app@db.example.internal/strix",
		"STRIX_JOB":             "bad job",
		"STRIX_INGEST_INTERVAL": "soon",
	}
	if _, err := LoadDatabaseURL(lookupFrom(env)); err != nil {
		t.Errorf("LoadDatabaseURL() error = %v, want nil: it must validate only STRIX_DATABASE_URL", err)
	}
}

func TestLoadIgnoresProcessEnvironment(t *testing.T) {
	// Not parallel: t.Setenv changes the process environment for this test only.
	t.Setenv("STRIX_MIMIR_URL", "http://from-process.example.internal/prometheus")
	env := validEnv()
	delete(env, "STRIX_MIMIR_URL")
	_, err := loadEnv(env)
	requireConfigError(t, err, "STRIX_MIMIR_URL")
}
