package contracts

import "time"

// Limits on one POST /v1/ingest request (§3.2).
const (
	MaxCompressedBody   = 1 << 20 // bytes on the wire
	MaxDecompressedBody = 8 << 20 // bytes after gunzip (zip-bomb guard)
	MaxLogsPerBatch     = 1000
	MaxFramesPerBatch   = 100
)

// IngestBatch is the body of POST /v1/ingest. Every record in it shares drone_id and boot_id.
// The stats field of §3.2 arrives with the agent's queue in Phase 3.
type IngestBatch struct {
	BatchID   string           `json:"batch_id"`
	DroneID   string           `json:"drone_id"`
	BootID    string           `json:"boot_id"`
	SentAt    time.Time        `json:"sent_at"`
	Telemetry []TelemetryFrame `json:"telemetry"`
	Logs      []LogRecord      `json:"logs"`
}

// TelemetryFrame is one telemetry sample; (drone_id, boot_id, seq) is its idempotency key.
type TelemetryFrame struct {
	Seq                 uint64    `json:"seq"`
	TS                  time.Time `json:"ts"`
	Lat                 float64   `json:"lat"`
	Lon                 float64   `json:"lon"`
	AltM                float64   `json:"alt_m"`
	BatteryPct          float64   `json:"battery_pct"`
	SignalDBM           int       `json:"signal_dbm"`
	MotorTempC          float64   `json:"motor_temp_c"`
	OpStatus            OpStatus  `json:"op_status"`
	ReportingIntervalMS int       `json:"reporting_interval_ms"`
}

type Location struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// LogRecord is one enriched, self-contained log line; (drone_id, boot_id, seq) is its key.
// Kernel lines also carry error_code, flow_id and kernel_seq from struct kevent.
type LogRecord struct {
	DroneID     string    `json:"drone_id"`
	BootID      string    `json:"boot_id"`
	Seq         uint64    `json:"seq"`
	TS          time.Time `json:"ts"`
	Source      Source    `json:"source"`
	Level       Level     `json:"level"`
	Message     string    `json:"message"`
	ErrorCode   int32     `json:"error_code"`
	FlowID      string    `json:"flow_id,omitempty"` // hex: a uint64 doesn't fit in a JS number
	KernelSeq   *uint32   `json:"kernel_seq,omitempty"`
	Location    *Location `json:"location,omitempty"`
	FirmwareVer string    `json:"firmware_ver"`
}

// IngestResponse is the 200 body of POST /v1/ingest.
type IngestResponse struct {
	Telemetry TelemetryCounts `json:"telemetry"`
	Logs      LogCounts       `json:"logs"`
}

type TelemetryCounts struct {
	Accepted  int `json:"accepted"`
	Duplicate int `json:"duplicate"`
	Stale     int `json:"stale"` // always 0 until Phase 5 adds the ordering rule
}

type LogCounts struct {
	Accepted  int `json:"accepted"`
	Duplicate int `json:"duplicate"`
}
