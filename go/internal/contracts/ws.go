package contracts

// ServerFrame is every server → client WebSocket message: {"type":"batch","events":[…]} (§3.4).
type ServerFrame struct {
	Type   string  `json:"type"` // always "batch"
	Events []Event `json:"events"`
}

// Event is one entry of a frame: {"type":"log","data":{…}} (D-14).
type Event struct {
	Type EventType `json:"type"`
	Data any       `json:"data"`
}

type EventType string

// The event types Phase 1 sends. Phases 6–8 add alert, command, fleet_summary and lagged.
const (
	EventDroneState EventType = "drone_state" // Data: DroneView
	EventTelemetry  EventType = "telemetry"   // Data: TelemetryEvent
	EventLog        EventType = "log"         // Data: LogRecord
)

// TelemetryEvent is an accepted frame plus whose it is.
type TelemetryEvent struct {
	DroneID string `json:"drone_id"`
	BootID  string `json:"boot_id"`
	TelemetryFrame
}
