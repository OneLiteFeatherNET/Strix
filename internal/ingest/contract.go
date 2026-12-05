package ingest

// The Lanius telemetry contract as Strix reads it. Every name lives in this file so that a change
// on the live cluster touches one place.
//
// Verified on the live cluster (feather-core, synthetic record through alloy-receiver):
//   - Loki stream selector: {job="<STRIX_JOB>"}. The stream label job carries the OTLP service.name.
//   - Each log line is a JSON object with the keys "body" (the event name), "severity",
//     "attributes" (a flat map keyed by dotted OTel names), "resources" and
//     "instrumentation_scope". Strix reads the raw line, not the labels that Loki derives from it.
//
// Not verified yet: every attribute marked "provisional" below, and the body field. They follow the
// contract names and the attribute naming rule; see design.md Open Questions 2.
const (
	// LabelJob is the Loki stream label that the selector matches. Its value is STRIX_JOB.
	LabelJob = "job"

	// LogQLSelectorFormat is the stream selector, formatted with the job name.
	LogQLSelectorFormat = `{job="%s"}`

	// Verified attribute keys inside the "attributes" object of a line.
	AttrEvent     = "lanius.event"      // handshake, login, client_brand, chat, command, payload, disconnect
	AttrAddress   = "client.address"    // source address of the connection
	AttrSessionID = "lanius.session_id" // one TCP connection per session, canonical UUID
	AttrText      = "lanius.text"       // text typed by the bot, if any
	AttrUsername  = "lanius.username"   // name the bot used

	// Provisional attribute keys. Confirm them against the live contract before the code pull request.
	AttrDurationMs      = "lanius.duration_ms"      // on disconnect records, from the contract
	AttrCountry         = "geo.country"             // two-letter country code
	AttrCommand         = "lanius.command"          // provisional
	AttrIntent          = "lanius.intent"           // provisional
	AttrProtocolVersion = "lanius.protocol_version" // provisional
	AttrServerAddress   = "lanius.server_address"   // provisional
	AttrBrand           = "lanius.brand"            // provisional
	AttrPayloadKind     = "lanius.payload_kind"     // provisional
	AttrPayloadSource   = "lanius.payload_source"   // provisional
	AttrASN             = "geo.asn"                 // provisional
	AttrASOrg           = "geo.as_org"              // provisional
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
