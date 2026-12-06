package config

import (
	"crypto/x509"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

const (
	envOPNsenseURL      = "STRIX_OPNSENSE_URL"
	envOPNsenseKey      = "STRIX_OPNSENSE_API_KEY"
	envOPNsenseSecret   = "STRIX_OPNSENSE_API_SECRET"
	envOPNsenseCAFile   = "STRIX_OPNSENSE_CA_FILE"
	envOPNsenseInsecure = "STRIX_OPNSENSE_INSECURE_SKIP_VERIFY"
	envOPNsenseAlias    = "STRIX_OPNSENSE_ALIAS"
	envOPNsensePoll     = "STRIX_OPNSENSE_POLL_INTERVAL"
	envBanSchedule      = "STRIX_BAN_SCHEDULE"
	envBanLookback      = "STRIX_BAN_LOOKBACK"
	envLinkCapacity     = "STRIX_LINK_CAPACITY_BPS"

	defaultAlias        = "lanius_abuse"
	defaultPollInterval = 60 * time.Second
	minPollInterval     = 10 * time.Second
	defaultBanLookback  = 720 * time.Hour
	defaultLinkCapacity = 1000000000
	defaultBanSchedule  = "1h,6h,24h,168h,720h"
)

// aliasPattern limits the alias name, which is interpolated into the URL path of the firewall API.
var aliasPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// RateLimit is the firewall connection and the ban policy. The feature is enabled only when
// STRIX_OPNSENSE_URL is set; the other fields are then required or defaulted. The secret and the key
// are never logged or returned in an error.
type RateLimit struct {
	// Enabled is true when STRIX_OPNSENSE_URL is set.
	Enabled bool
	// URL is the https base URL of the firewall. Nil when disabled.
	URL *url.URL
	// APIKey and APISecret are the HTTP Basic credentials of the alias utility.
	APIKey    string
	APISecret string
	// CAFile is the PEM file with the firewall CA. Empty means the system trust store.
	CAFile string
	// InsecureSkipVerify disables the certificate check. Default false.
	InsecureSkipVerify bool
	// Alias is the firewall alias that holds the rate-limited sources. Default lanius_abuse.
	Alias string
	// PollInterval is the pause between two polls of the alias. Default 60s, at least 10s.
	PollInterval time.Duration
	// Policy is the ban schedule and its lookback window.
	Policy store.BanPolicy
}

// loadRateLimit reads the rate-limit settings. The schedule, the lookback and the link capacity are
// checked even when the feature is disabled, so that a malformed value never hides until it is used.
func loadRateLimit(lookup func(string) (string, bool)) (RateLimit, int64, error) {
	rl := RateLimit{Alias: defaultAlias, PollInterval: defaultPollInterval}

	durations, err := parseSchedule(lookup)
	if err != nil {
		return RateLimit{}, 0, err
	}
	rl.Policy.Durations = durations
	rl.Policy.Lookback = defaultBanLookback
	if value, ok := setting(lookup, envBanLookback); ok {
		d, err := time.ParseDuration(value)
		if err != nil || d <= 0 {
			return RateLimit{}, 0, Error{Variable: envBanLookback, Reason: "must be a positive duration such as 720h"}
		}
		rl.Policy.Lookback = d
	}

	capacity := int64(defaultLinkCapacity)
	if value, ok := setting(lookup, envLinkCapacity); ok {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 {
			return RateLimit{}, 0, Error{Variable: envLinkCapacity, Reason: "must be a positive integer in bits per second"}
		}
		capacity = n
	}

	rawURL, ok := setting(lookup, envOPNsenseURL)
	if !ok {
		return rl, capacity, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return RateLimit{}, 0, Error{Variable: envOPNsenseURL, Reason: "must be an absolute https URL"}
	}
	if u.User != nil {
		return RateLimit{}, 0, Error{Variable: envOPNsenseURL, Reason: "must not contain user information"}
	}
	rl.Enabled = true
	rl.URL = u

	if rl.APIKey, ok = setting(lookup, envOPNsenseKey); !ok {
		return RateLimit{}, 0, Error{Variable: envOPNsenseKey, Reason: "is required when " + envOPNsenseURL + " is set"}
	}
	if rl.APISecret, ok = setting(lookup, envOPNsenseSecret); !ok {
		return RateLimit{}, 0, Error{Variable: envOPNsenseSecret, Reason: "is required when " + envOPNsenseURL + " is set"}
	}

	if value, ok := setting(lookup, envOPNsenseAlias); ok {
		if !aliasPattern.MatchString(value) {
			return RateLimit{}, 0, Error{Variable: envOPNsenseAlias, Reason: "must be 1 to 64 letters, digits, '_', '.' or '-'"}
		}
		rl.Alias = value
	}

	if value, ok := setting(lookup, envOPNsensePoll); ok {
		d, err := time.ParseDuration(value)
		if err != nil || d < minPollInterval {
			return RateLimit{}, 0, Error{Variable: envOPNsensePoll, Reason: "must be a duration of at least 10s"}
		}
		rl.PollInterval = d
	}

	if value, ok := setting(lookup, envOPNsenseInsecure); ok {
		switch value {
		case "true":
			rl.InsecureSkipVerify = true
		case "false":
		default:
			return RateLimit{}, 0, Error{Variable: envOPNsenseInsecure, Reason: "must be true or false"}
		}
	}

	if value, ok := setting(lookup, envOPNsenseCAFile); ok {
		if err := checkCAFile(value); err != nil {
			return RateLimit{}, 0, Error{Variable: envOPNsenseCAFile, Reason: "must be a readable PEM file with a certificate"}
		}
		rl.CAFile = value
	}
	return rl, capacity, nil
}

// parseSchedule reads the comma-separated ban durations of STRIX_BAN_SCHEDULE. Each entry is a
// positive duration in Go syntax; the default applies when the variable is unset or empty.
func parseSchedule(lookup func(string) (string, bool)) ([]time.Duration, error) {
	raw, ok := setting(lookup, envBanSchedule)
	if !ok {
		raw = defaultBanSchedule
	}
	var out []time.Duration
	for _, part := range strings.Split(raw, ",") {
		d, err := time.ParseDuration(strings.TrimSpace(part))
		if err != nil || d <= 0 {
			return nil, Error{Variable: envBanSchedule, Reason: "must be a comma-separated list of positive durations such as 1h,6h,24h"}
		}
		out = append(out, d)
	}
	return out, nil
}

// checkCAFile reports an error unless path is a readable PEM file that holds a certificate.
func checkCAFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !x509.NewCertPool().AppendCertsFromPEM(data) {
		return errNoCertificate
	}
	return nil
}

var errNoCertificate = errors.New("no certificate in PEM file")

// Operator is the configuration of the operator commands: the database and the firewall. It needs
// neither the Mimir nor the Loki settings.
type Operator struct {
	// DatabaseURL is the PostgreSQL connection URL. It is a credential and must never be logged.
	DatabaseURL string
	// RateLimit is the firewall connection and the ban policy. Its Enabled field is false when the
	// firewall is not configured.
	RateLimit RateLimit
}

// LoadOperator reads the settings of the operator commands through lookup. The same rules as in Load
// apply to the values it reads, and its errors never contain a value.
func LoadOperator(lookup func(string) (string, bool)) (Operator, error) {
	dsn, err := databaseURL(lookup)
	if err != nil {
		return Operator{}, err
	}
	rl, _, err := loadRateLimit(lookup)
	if err != nil {
		return Operator{}, err
	}
	return Operator{DatabaseURL: dsn, RateLimit: rl}, nil
}
