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

// The event types the server sends. Telemetry is not an event: drone_state carries the latest
// values (§3.4).
const (
	EventDroneState EventType = "drone_state" // Data: DroneView
	EventLog        EventType = "log"         // Data: LogRecord
	EventAlert      EventType = "alert"       // Data: Alert
	EventCommand    EventType = "command"     // Data: Command
)
