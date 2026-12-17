// Package agent is the on-drone pipeline: it turns kernel events and the agent's own log lines
// into enriched records, holds them in bounded priority queues, and ships them to the server.
//
//	kbridge.Source ─► Enricher ─► queue.Queue ─┐                       ┌─► shipper (retry, backoff)
//	agent's slog ──► Enricher ─►  (2 lanes)    ├─► assemble batch ────►┤
//	Env.Telemetry ─► queue.TelemetryBuffer ────┘   (newest first)      └─► POST /v1/ingest
//
// Producers never block and never allocate in the queues. Whatever doesn't fit is dropped by
// priority and counted.
package agent

import (
	"time"

	"dronewatch/internal/contracts"
)

// Env is what the agent asks the drone about itself: where it is, and what its sensors read.
// The simulator implements it (Phase 5; until then a constant home position and constant
// telemetry stand behind it). Methods are called from several goroutines, so implementations
// must be safe for concurrent use.
type Env interface {
	// Location is the drone's current position, copied into every log line.
	Location() contracts.Location
	// Telemetry samples the sensors. The agent overwrites Seq, TS and ReportingIntervalMS.
	Telemetry(now time.Time) contracts.TelemetryFrame
}
