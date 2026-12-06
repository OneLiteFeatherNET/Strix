package ingest

// The Lanius telemetry contract as Strix reads it. Every name lives in this file so that a change
// on the live cluster touches one place.
//
// Verified on the live cluster with Lanius 1.0.0:
//   - Loki stream selector: {job="<STRIX_JOB>"}. The stream label job carries the OTLP service.name.
//   - Each log line is a JSON object with the keys "body", "severity", "attributes" (a flat map
//     keyed by dotted OTel names), "resources" and "instrumentation_scope". Strix reads the raw
//     line, not the labels that Loki derives from it.
//   - The body is the event name, the same value as the lanius.event attribute.
//   - A disconnect line carries no client.address. The ingester takes the address of the session
//     from the other lines of the session; see storePage.
//   - Numeric attributes such as lanius.protocol_version, lanius.server_port and lanius.duration_ms
//     are JSON numbers. Readers also accept numeric strings.
//   - The resource service.instance.id names the Lanius pod. A session is identified by
//     lanius.session_id alone, not by the pod that served it.
//
// Not verified yet: every attribute marked "provisional" below. They follow the contract names and
// the attribute naming rule; see design.md Open Questions 2.
const (
	// LabelJob is the Loki stream label that the selector matches. Its value is STRIX_JOB.
	LabelJob = "job"

	// LogQLSelectorFormat is the stream selector, formatted with the job name.
	LogQLSelectorFormat = `{job="%s"}`

	// Verified attribute keys inside the "attributes" object of a line.
	AttrEvent           = "lanius.event"            // handshake, login, client_brand, chat, command, payload, disconnect
	AttrAddress         = "client.address"          // source address of the connection; absent on disconnect lines
	AttrSessionID       = "lanius.session_id"       // one TCP connection per session, canonical UUID
	AttrText            = "lanius.text"             // text typed by the bot, if any
	AttrUsername        = "lanius.username"         // name the bot used
	AttrServerPort      = "lanius.server_port"      // port of the Lanius server; a JSON number, documented but not stored
	AttrIntent          = "lanius.intent"           // handshake intent, for example status or login
	AttrProtocolVersion = "lanius.protocol_version" // a JSON number
	AttrServerAddress   = "lanius.server_address"   // address the client connected to
	AttrDurationMs      = "lanius.duration_ms"      // a JSON number on disconnect records
	AttrBytesIn         = "lanius.bytes_in"         // payload bytes received from the bot; disconnect records only
	AttrBytesOut        = "lanius.bytes_out"        // payload bytes sent to the bot; disconnect records only

	// Provisional attribute keys. Confirm them against the live contract before the code pull request.
	AttrCountry       = "geo.country"           // two-letter country code
	AttrCommand       = "lanius.command"        // provisional
	AttrBrand         = "lanius.brand"          // provisional
	AttrPayloadKind   = "lanius.payload_kind"   // provisional
	AttrPayloadSource = "lanius.payload_source" // provisional
	AttrASN           = "geo.asn"               // provisional
	AttrASOrg         = "geo.as_org"            // provisional
)

// Provisional attribute keys of the client identity of a login. Lanius adds them in a separate change.
const (
	AttrClientUUID     = "lanius.client_uuid"      // the UUID the client sent in the login handshake
	AttrClientUUIDKind = "lanius.client_uuid_kind" // offline when the UUID is the offline-mode UUID of the name, otherwise other
)

// Kinds of client UUID carried in AttrClientUUIDKind.
const (
	ClientUUIDKindOffline = "offline"
	ClientUUIDKindOther   = "other"
)

// Event names carried in AttrEvent.
const (
	EventHandshake   = "handshake"
	EventLogin       = "login"
	EventClientBrand = "client_brand"
	EventChat        = "chat"
	EventCommand     = "command"
	EventPayload     = "payload"
	EventDisconnect  = "disconnect"
)

// Intent value that marks a status handshake (ping stage).
const IntentStatus = "status"

// Command names whose text never leaves the ingester (bot-profiles spec: passwords never stored).
var PasswordCommands = map[string]bool{
	"login":    true,
	"l":        true,
	"register": true,
	"reg":      true,
}
