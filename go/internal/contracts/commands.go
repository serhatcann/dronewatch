package contracts

import (
	"encoding/json"
	"time"
)

// CommandType is what an operator can ask a drone to do (§3.3).
type CommandType string

const (
	CommandReturnToBase         CommandType = "RETURN_TO_BASE"
	CommandSetReportingInterval CommandType = "SET_REPORTING_INTERVAL"
)

// CommandStatus is where a command is in its lifecycle (§3.6). COMPLETED, FAILED and TIMED_OUT
// are final.
type CommandStatus string

const (
	CommandPending   CommandStatus = "PENDING"
	CommandDelivered CommandStatus = "DELIVERED"
	CommandCompleted CommandStatus = "COMPLETED"
	CommandFailed    CommandStatus = "FAILED"
	CommandTimedOut  CommandStatus = "TIMED_OUT"
)

// Command is a row of the commands table (§3.5): the 202 body of POST
// /api/drones/{id}/commands, the data of a command event, and the 200 body of an ack. Times are
// server times.
type Command struct {
	ID          string          `json:"id"`
	DroneID     string          `json:"drone_id"`
	Type        CommandType     `json:"type"`
	Params      json.RawMessage `json:"params"`
	Status      CommandStatus   `json:"status"`
	CreatedAt   time.Time       `json:"created_at"`
	DeliveredAt *time.Time      `json:"delivered_at"`
	CompletedAt *time.Time      `json:"completed_at"` // when the result, COMPLETED or FAILED, arrived
	ExpiresAt   time.Time       `json:"expires_at"`   // deadline for delivery while PENDING, for a result while DELIVERED
	Error       *string         `json:"error"`        // why it FAILED or TIMED_OUT
	Version     int64           `json:"version"`      // clients keep the highest
	UpdatedAt   time.Time       `json:"updated_at"`
}

// CreateCommandRequest is the body of POST /api/drones/{id}/commands, sent with an
// Idempotency-Key header.
type CreateCommandRequest struct {
	Type   CommandType     `json:"type"`
	Params json.RawMessage `json:"params,omitempty"`
}

// SetReportingIntervalParams are the params of SET_REPORTING_INTERVAL. The server checks only
// that interval_s is an integer; the drone decides which values it supports (1–60 s).
type SetReportingIntervalParams struct {
	IntervalS *int `json:"interval_s"`
}

// AgentCommand is a command as the agent receives it from GET /v1/agent/commands (§3.2).
type AgentCommand struct {
	ID        string          `json:"id"`
	Type      CommandType     `json:"type"`
	Params    json.RawMessage `json:"params"`
	CreatedAt time.Time       `json:"created_at"`
	ExpiresAt time.Time       `json:"expires_at"`
}

// AgentCommandList is the 200 body of GET /v1/agent/commands. The list may be empty.
type AgentCommandList struct {
	Commands []AgentCommand `json:"commands"`
}

// CommandAck is the body of POST /v1/agent/commands/{id}/ack. Status is DELIVERED, COMPLETED or
// FAILED; TS is the drone's clock, for its own logs: the server records its own receive time.
type CommandAck struct {
	Status CommandStatus `json:"status"`
	Error  *string       `json:"error"`
	TS     time.Time     `json:"ts"`
}
