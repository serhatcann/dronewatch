package contracts

import "time"

// Limits on one POST /v1/ingest request (§3.2).
const (
	MaxCompressedBody   = 1 << 20 // bytes on the wire
	MaxDecompressedBody = 8 << 20 // bytes after gunzip (zip-bomb guard)
	MaxLogsPerBatch     = 1000
	MaxFramesPerBatch   = 100
	MaxFutureSkew       = 5 * time.Minute // a ts further ahead of the server clock is rejected
)

// MaxDroneIDLen bounds a drone ID; see ValidDroneID.
const MaxDroneIDLen = 64

// ValidDroneID reports whether id can name a drone: 1 to MaxDroneIDLen characters from
// [A-Za-z0-9._-], such as drn-0042.
func ValidDroneID(id string) bool {
	if id == "" || len(id) > MaxDroneIDLen {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// IngestBatch is the body of POST /v1/ingest. Every record in it shares drone_id and boot_id.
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

// IngestResponse is the 200 body of POST /v1/ingest. The counts partition the batch: every
// frame is exactly one of accepted, duplicate or stale.
type IngestResponse struct {
	Telemetry TelemetryCounts `json:"telemetry"`
	Logs      LogCounts       `json:"logs"`
}

type TelemetryCounts struct {
	Accepted  int `json:"accepted"`  // stored and applied to the drone's state
	Duplicate int `json:"duplicate"` // already stored: the idempotency key matched
	Stale     int `json:"stale"`     // stored as history, but not newer than the state (§3.6)
}

type LogCounts struct {
	Accepted  int `json:"accepted"`
	Duplicate int `json:"duplicate"`
}
