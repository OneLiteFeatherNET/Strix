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
	// RateLimitedSources counts the public addresses with an active ban. It is independent of the range.
	RateLimitedSources int64 `json:"rateLimitedSources"`
	// PeakBitsPerSecond is the highest sum of inbound and outbound payload rates of the range, in bits
	// per second, or null when Mimir has no sample.
	PeakBitsPerSecond *int64 `json:"peakBitsPerSecond"`
	// LinkCapacityBitsPerSecond is the configured capacity of the honeypot link.
	LinkCapacityBitsPerSecond int64 `json:"linkCapacityBitsPerSecond"`
	// TrafficBasis names what the traffic figures measure: payload bytes, not wire bytes.
	TrafficBasis string `json:"trafficBasis"`
	// Simulation describes the simulated Paper server. It is null when Mimir has no simulation sample
	// in the range, which is the case while the simulation is switched off.
	Simulation *Simulation `json:"simulation"`
}

// trafficBasis is the value of Document.TrafficBasis. The figures count payload that Lanius sent and
// received; TCP/IP headers and traffic dropped before Lanius are not included.
const trafficBasis = "payload-estimate"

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
	// BytesIn and BytesOut are the payload bytes of the sessions that started in the range, or null
	// when none has a value.
	BytesIn  *int64 `json:"bytesIn"`
	BytesOut *int64 `json:"bytesOut"`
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

// Simulation is the simulated server of one range. Players are the largest population of one pod: the
// figures are the maximum over all pods, never their sum.
type Simulation struct {
	// PlayersNow is the newest sample of the last five minutes, or null when there is none.
	PlayersNow *int64 `json:"playersNow"`
	// PlayersPeak is the largest sample of the range.
	PlayersPeak int64 `json:"playersPeak"`
	// Points follow the steps of Series.Points, with the same timestamps.
	Points []SimPoint `json:"points"`
	// Interactions counts the interactions of the range per kind, in the fixed order of
	// interactionKinds.
	Interactions []Entry `json:"interactions"`
}

// SimPoint is one step of the simulated curve.
type SimPoint struct {
	// T is the start of the bucket in UTC, RFC 3339, as in Point.T.
	T string `json:"t"`
	// Players is the largest sample of the bucket, or null when the bucket has no sample.
	Players *int64 `json:"players"`
}

// Entry is one row of a top list.
type Entry struct {
	// Key is the label value: a country code, brand, command, protocol version or payload kind.
	Key string `json:"key"`
	// Count is the number of occurrences in the range.
	Count int64 `json:"count"`
}
