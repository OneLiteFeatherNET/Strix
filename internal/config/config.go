// Package config reads the Strix service configuration through an injected lookup function.
// The package never reads the process environment itself, so the caller decides where the
// values come from. Errors name the variable and never contain its value, because the
// database URL is a credential.
package config

import (
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	defaultListen         = ":8080"
	defaultJob            = "lanius"
	defaultIngestInterval = 30 * time.Second
	minIngestInterval     = 5 * time.Second
)

const (
	envListen         = "STRIX_LISTEN"
	envMimirURL       = "STRIX_MIMIR_URL"
	envLokiURL        = "STRIX_LOKI_URL"
	envDatabaseURL    = "STRIX_DATABASE_URL"
	envJob            = "STRIX_JOB"
	envIngestInterval = "STRIX_INGEST_INTERVAL"
	envAllowedOrigins = "STRIX_ALLOWED_ORIGINS"
)

// jobPattern limits the job name, which is interpolated into LogQL and PromQL selectors.
var jobPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// Config holds the validated settings of the Strix service.
type Config struct {
	// Listen is the address the HTTP server binds to. Default ":8080".
	Listen string
	// MimirURL is the absolute http or https base URL of the Mimir query API. Required.
	MimirURL *url.URL
	// LokiURL is the absolute http or https base URL of the Loki query API. Required.
	LokiURL *url.URL
	// DatabaseURL is the PostgreSQL connection URL. Required. It is a credential and must never be logged.
	DatabaseURL string
	// Job selects the Loki stream and the Mimir job label. Default "lanius".
	Job string
	// IngestInterval is the pause between Loki polls. Default 30s, at least 5s.
	IngestInterval time.Duration
	// AllowedOrigins lists the browser origins allowed by CORS. Optional.
	AllowedOrigins []string
}

// Error reports an invalid setting. Variable names the environment variable, and Reason is a
// fixed description that never contains the value of any variable.
type Error struct {
	// Variable is the name of the environment variable, for example STRIX_JOB.
	Variable string
	// Reason describes what is wrong with the value, without quoting it.
	Reason string
}

// Error returns the message "config: <variable>: <reason>".
func (e Error) Error() string {
	return "config: " + e.Variable + ": " + e.Reason
}

// Load reads the service configuration through lookup, which reports a value and whether the
// key is present. A present but empty value counts as missing: a required setting is then
// reported as required, and an optional setting takes its default. Load returns the first
// invalid setting as an Error. lookup must not be nil.
func Load(lookup func(key string) (value string, present bool)) (Config, error) {
	cfg := Config{
		Listen:         defaultListen,
		Job:            defaultJob,
		IngestInterval: defaultIngestInterval,
	}

	if value, ok := setting(lookup, envListen); ok {
		cfg.Listen = value
	}

	mimir, err := requiredHTTPURL(lookup, envMimirURL)
	if err != nil {
		return Config{}, err
	}
	cfg.MimirURL = mimir

	loki, err := requiredHTTPURL(lookup, envLokiURL)
	if err != nil {
		return Config{}, err
	}
	cfg.LokiURL = loki

	dsn, err := databaseURL(lookup)
	if err != nil {
		return Config{}, err
	}
	cfg.DatabaseURL = dsn

	if value, ok := setting(lookup, envJob); ok {
		if !jobPattern.MatchString(value) {
			return Config{}, Error{Variable: envJob, Reason: "must be 1 to 64 letters, digits, '_', '.' or '-'"}
		}
		cfg.Job = value
	}

	if value, ok := setting(lookup, envIngestInterval); ok {
		interval, err := parseIngestInterval(value)
		if err != nil {
			return Config{}, err
		}
		cfg.IngestInterval = interval
	}

	if value, ok := setting(lookup, envAllowedOrigins); ok {
		origins, err := parseAllowedOrigins(value)
		if err != nil {
			return Config{}, err
		}
		cfg.AllowedOrigins = origins
	}

	return cfg, nil
}

// LoadDatabaseURL validates only STRIX_DATABASE_URL and returns it unchanged. The operator
// command uses it, so it does not require the other settings. The same rules apply as in Load,
// and the error never contains the value. lookup must not be nil.
func LoadDatabaseURL(lookup func(string) (string, bool)) (string, error) {
	return databaseURL(lookup)
}

// setting returns the value of key and whether it is present and not empty.
func setting(lookup func(string) (string, bool), key string) (string, bool) {
	value, present := lookup(key)
	return value, present && value != ""
}

// requiredHTTPURL reads a required absolute http or https URL with a host.
func requiredHTTPURL(lookup func(string) (string, bool), key string) (*url.URL, error) {
	value, ok := setting(lookup, key)
	if !ok {
		return nil, Error{Variable: key, Reason: "is required"}
	}
	// The parse error is deliberately discarded: url.Parse echoes the input, which may be a credential.
	u, err := url.Parse(value)
	if err != nil || !isHTTPScheme(u.Scheme) || u.Hostname() == "" {
		return nil, Error{Variable: key, Reason: "must be an absolute http or https URL with a host"}
	}
	return u, nil
}

// databaseURL reads the required PostgreSQL connection URL.
func databaseURL(lookup func(string) (string, bool)) (string, error) {
	value, ok := setting(lookup, envDatabaseURL)
	if !ok {
		return "", Error{Variable: envDatabaseURL, Reason: "is required"}
	}
	// The parse error is deliberately discarded: url.Parse echoes the input, which is a credential.
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" {
		return "", Error{Variable: envDatabaseURL, Reason: "must be a PostgreSQL connection URL with a host"}
	}
	return value, nil
}

// parseIngestInterval parses a duration and enforces the minimum poll interval.
func parseIngestInterval(value string) (time.Duration, error) {
	interval, err := time.ParseDuration(value)
	if err != nil {
		return 0, Error{Variable: envIngestInterval, Reason: "must be a duration such as 30s"}
	}
	if interval < minIngestInterval {
		return 0, Error{Variable: envIngestInterval, Reason: "must be at least 5s"}
	}
	return interval, nil
}

// parseAllowedOrigins splits a comma-separated list, trims each item and drops empty items.
func parseAllowedOrigins(value string) ([]string, error) {
	var origins []string
	for _, item := range strings.Split(value, ",") {
		origin := strings.TrimSpace(item)
		if origin == "" {
			continue
		}
		if !isOrigin(origin) {
			return nil, Error{Variable: envAllowedOrigins, Reason: "each origin must be scheme://host[:port] with http or https and no path"}
		}
		origins = append(origins, origin)
	}
	return origins, nil
}

// isOrigin reports whether raw has the form scheme://host[:port] with an http or https scheme.
// It rejects a path, including a trailing slash, as well as a query, a fragment and user information.
func isOrigin(raw string) bool {
	if strings.ContainsAny(raw, "?#") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return isHTTPScheme(u.Scheme) &&
		u.Hostname() != "" &&
		u.Opaque == "" &&
		u.User == nil &&
		u.Path == "" &&
		u.RawPath == ""
}

// isHTTPScheme reports whether scheme is http or https. url.Parse has already lowercased it.
func isHTTPScheme(scheme string) bool {
	return scheme == "http" || scheme == "https"
}
