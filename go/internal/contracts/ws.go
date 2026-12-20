package contracts

// ServerFrame is every server → client WebSocket message: {"type":"batch","events":[…]}.
type ServerFrame struct {
	Type   string  `json:"type"` // always "batch"
	Events []Event `json:"events"`
}

// Event is one entry of a frame: {"type":"log","data":{…}}.
type Event struct {
	Type EventType `json:"type"`
	Data any       `json:"data"`
}

type EventType string

// The event types the server sends. Telemetry is not an event: drone_state carries the latest
// values.
const (
	EventDroneState EventType = "drone_state" // topic fleet; Data: DroneView
	EventAlert      EventType = "alert"       // topic fleet; Data: Alert
	EventCommand    EventType = "command"     // topic fleet; Data: Command
	EventLog        EventType = "log"         // topic logs; Data: LogRecord
	EventLagged     EventType = "lagged"      // either topic; Data: Lagged
)

// Topic is what a client subscribes to.
type Topic string

const (
	TopicFleet Topic = "fleet" // drone_state, alert and command events: the whole fleet, or one drone
	TopicLogs  Topic = "logs"  // log events, filtered on the server by the client's LogFilter
)

// TopicOf is the topic an event is published on.
func TopicOf(t EventType) Topic {
	if t == EventLog {
		return TopicLogs
	}
	return TopicFleet
}

// ClientMessage is every client → server message:
//
//	{"op":"subscribe","topic":"fleet"}
//	{"op":"subscribe","topic":"fleet","drone":"drn-0042"}
//	{"op":"subscribe","topic":"logs","filter":{"drone":"drn-00","min_level":"WARN","source":"kernel"}}
//	{"op":"unsubscribe","topic":"logs"}
//
// Subscribing to a topic again replaces its filter.
type ClientMessage struct {
	Op     string    `json:"op"` // "subscribe" or "unsubscribe"
	Topic  Topic     `json:"topic"`
	Drone  string    `json:"drone"`  // fleet only: this drone's events alone, by exact ID; empty for the whole fleet
	Filter LogFilter `json:"filter"` // logs only
}

// LogFilter selects log lines, for the logs topic and for GET /api/logs. Each field is optional,
// and an empty one matches everything.
type LogFilter struct {
	Drone    string `json:"drone,omitempty"`     // a case-insensitive substring of the drone ID
	MinLevel Level  `json:"min_level,omitempty"` // this level and above
	Source   Source `json:"source,omitempty"`
}

// Valid reports whether every field that is set holds an allowed value.
func (f LogFilter) Valid() bool {
	if len(f.Drone) > MaxDroneIDLen {
		return false
	}
	if _, ok := f.MinLevel.Rank(); f.MinLevel != "" && !ok {
		return false
	}
	return f.Source == "" || f.Source.Valid()
}

// Lagged is the data of a lagged event: the server dropped this many of the client's events on
// topic because the client was too slow to take them. The client refetches its snapshots.
type Lagged struct {
	Topic   Topic  `json:"topic"`
	Dropped uint64 `json:"dropped"`
}
