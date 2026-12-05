package stats

// Document is the response of GET /v1/stats. Its JSON keys are the contract of design.md, "Response
// contract", and the honeypot-stats-api spec. It carries counts and protocol-level keys only: no
// source address, username, text or network operator.
type Document struct {
	// GeneratedAt is the time of the backend fetch in UTC, RFC 3339, to the second.
	GeneratedAt string `json:"generatedAt"`
	// Range is the requested range name: 24h, 7d or 30d.
	Range string `json:"range"`
	// Totals holds the counters of the range.
	Totals Totals `json:"totals"`
	// Series is the time series of the range.
	Series Series `json:"series"`
	// TopCountries lists the countries with the most handshakes. It never contains "unknown".
	TopCountries []Entry `json:"topCountries"`
	// TopClientBrands lists the client brands with the most client-brand reports.
	TopClientBrands []Entry `json:"topClientBrands"`
	// TopCommands lists the commands with the most uses.
	TopCommands []Entry `json:"topCommands"`
	// ProtocolVersions lists the protocol versions with the most handshakes.
	ProtocolVersions []Entry `json:"protocolVersions"`
	// PayloadKinds lists the payload kinds with the most detections.
	PayloadKinds []Entry `json:"payloadKinds"`
}

// Totals are the counters of one range. UniqueSources is nil when the store could not count them.
type Totals struct {
	// Handshakes counts all handshakes.
	Handshakes int64 `json:"handshakes"`
	// StatusPings counts handshakes with intent status.
	StatusPings int64 `json:"statusPings"`
	// LoginAttempts counts login handshakes.
	LoginAttempts int64 `json:"loginAttempts"`
	// Commands counts commands.
	Commands int64 `json:"commands"`
	// ChatMessages counts chat messages.
	ChatMessages int64 `json:"chatMessages"`
	// Payloads counts payload detections of all kinds.
	Payloads int64 `json:"payloads"`
	// UniqueSources counts distinct source addresses with a handshake in the range. It is null when
	// the count failed.
	UniqueSources *int64 `json:"uniqueSources"`
}

// Series is the time series of one range.
type Series struct {
	// Step is the resolution of the points: 1h, 6h or 1d.
	Step string `json:"step"`
	// Points are the values per step in time order.
	Points []Point `json:"points"`
}

// Point is one step of the series.
type Point struct {
	// T is the start of the bucket [T, T+step) in UTC, RFC 3339. The last point is the bucket in
	// progress at the time of the request, so its counts run up to that time.
	T string `json:"t"`
	// StatusPings counts status handshakes in the step.
	StatusPings int64 `json:"statusPings"`
	// Logins counts login attempts in the step.
	Logins int64 `json:"logins"`
}

// Entry is one row of a top list.
type Entry struct {
	// Key is the label value: a country code, brand, command, protocol version or payload kind.
	Key string `json:"key"`
	// Count is the number of occurrences in the range.
	Count int64 `json:"count"`
}
