// Package agent is the on-drone pipeline: it turns kernel events and the agent's own log lines
// into enriched records, holds them in bounded priority queues, and ships them to the server.
//
//	kbridge.Source ─► Enricher ─► queue.Queue ─┐                       ┌─► shipper (retry, backoff)
//	agent's slog ──► Enricher ─►  (2 lanes)    ├─► assemble batch ────►┤
//	Env.Telemetry ─► queue.TelemetryBuffer ────┘   (newest first)      └─► POST /v1/ingest
//
//	GET /v1/agent/commands (long-poll) ─► ack DELIVERED ─► execute ─► ack COMPLETED or FAILED
//
// Producers never block and never allocate in the queues. Whatever doesn't fit is dropped by
// priority and counted.
package agent

import (
	"time"

	"dronewatch/internal/contracts"
)

// Env is the drone the agent runs on: where it is, what its sensors read, and the one maneuver
// an operator can order. The simulator implements it. Methods are called from several
// goroutines, so implementations must be safe for concurrent use.
type Env interface {
	// Location is the drone's current position, copied into every log line.
	Location() contracts.Location
	// Telemetry samples the sensors. The agent overwrites Seq, TS and ReportingIntervalMS.
	Telemetry(now time.Time) contracts.TelemetryFrame
	// ReturnToBase starts a flight home, after which the drone charges. It fails when the drone
	// can't, for example because it is already charging at its base.
	ReturnToBase() error
}
