// Package ingest serves POST /v1/ingest (§3.2).
package ingest

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"dronewatch/internal/contracts"
)

// RequestError is a rejected request: an HTTP status and a message for the client.
type RequestError struct {
	Status int
	Msg    string
}

func (e *RequestError) Error() string { return fmt.Sprintf("%d: %s", e.Status, e.Msg) }

func badRequest(format string, args ...any) *RequestError {
	return &RequestError{http.StatusBadRequest, fmt.Sprintf(format, args...)}
}

var errTooLarge = &RequestError{http.StatusRequestEntityTooLarge, "body too large"}

// Decode reads an optionally gzipped JSON batch and validates it against the server clock now. The body is bounded twice
// (house rule 2): 1 MiB from the network and 8 MiB out of gunzip, against zip bombs.
func Decode(w http.ResponseWriter, r *http.Request, now time.Time) (*contracts.IngestBatch, *RequestError) {
	body := http.MaxBytesReader(w, r.Body, contracts.MaxCompressedBody)
	var src io.Reader = body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(body)
		if err != nil {
			return nil, readError(err)
		}
		src = gz
	}
	// One byte past the limit, so an oversized body is detected rather than truncated.
	data, err := io.ReadAll(io.LimitReader(src, contracts.MaxDecompressedBody+1))
	if err != nil {
		return nil, readError(err)
	}
	if len(data) > contracts.MaxDecompressedBody {
		return nil, errTooLarge
	}

	var b contracts.IngestBatch
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, badRequest("invalid JSON: %v", err)
	}
	if rerr := Validate(&b, now); rerr != nil {
		return nil, rerr
	}
	return &b, nil
}

func readError(err error) *RequestError {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return errTooLarge
	}
	return badRequest("unreadable body: %v", err)
}

// Limits on field values. They guard the database (a value it would refuse makes every retry
// fail) and keep implausible readings out of state and alert rules.
const (
	maxIDLen      = 64
	maxMessageLen = 1024
	maxFirmware   = 64
	maxFlowIDLen  = 16 // a uint64 in hex
	minIntervalMS = 1
	maxIntervalMS = 300_000
)

// Validate checks everything the rest of the pipeline relies on: record identity, batch limits,
// enums, value ranges and timestamps. now is the server's clock; a ts more than
// contracts.MaxFutureSkew ahead of it is rejected. Validate also rewrites boot_id in its
// canonical lower-case form, because the ordering rule compares boot IDs as text.
func Validate(b *contracts.IngestBatch, now time.Time) *RequestError {
	if !validDroneID(b.DroneID) {
		return badRequest("drone_id must be 1-%d characters from [A-Za-z0-9._-]", maxIDLen)
	}
	boot, err := uuid.Parse(b.BootID)
	if err != nil {
		return badRequest("boot_id must be a UUID")
	}
	b.BootID = boot.String()
	if len(b.Telemetry) > contracts.MaxFramesPerBatch || len(b.Logs) > contracts.MaxLogsPerBatch {
		return badRequest("at most %d frames and %d logs per batch", contracts.MaxFramesPerBatch, contracts.MaxLogsPerBatch)
	}
	limit := now.Add(contracts.MaxFutureSkew)
	for i, f := range b.Telemetry {
		if msg := checkFrame(f, limit); msg != "" {
			return badRequest("telemetry[%d]: %s", i, msg)
		}
	}
	for i := range b.Logs {
		if msg := checkLog(&b.Logs[i], b, limit); msg != "" {
			return badRequest("logs[%d]: %s", i, msg)
		}
	}
	return nil
}

func validDroneID(id string) bool {
	if id == "" || len(id) > maxIDLen {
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

// checkFrame returns what is wrong with a telemetry frame, or "".
func checkFrame(f contracts.TelemetryFrame, limit time.Time) string {
	switch {
	case f.Seq > math.MaxInt64: // seq is a BIGINT
		return "seq out of range"
	case f.TS.After(limit):
		return "ts is too far in the future"
	case !f.OpStatus.Valid():
		return fmt.Sprintf("unknown op_status %q", f.OpStatus)
	case !inRange(f.Lat, -90, 90) || !inRange(f.Lon, -180, 180):
		return "lat/lon out of range"
	case !inRange(f.AltM, -500, 50_000):
		return "alt_m out of range"
	case !inRange(f.BatteryPct, 0, 100):
		return "battery_pct out of range"
	case f.SignalDBM < -200 || f.SignalDBM > 0:
		return "signal_dbm out of range"
	case !inRange(f.MotorTempC, -100, 500):
		return "motor_temp_c out of range"
	case f.ReportingIntervalMS < minIntervalMS || f.ReportingIntervalMS > maxIntervalMS:
		return "reporting_interval_ms out of range"
	}
	return ""
}

// checkLog returns what is wrong with a log record, or "". Strings are checked for the NUL
// byte, which JSON can carry but a PostgreSQL TEXT column refuses: left in, it would fail the
// whole transaction on every retry.
func checkLog(l *contracts.LogRecord, b *contracts.IngestBatch, limit time.Time) string {
	boot, err := uuid.Parse(l.BootID)
	if err != nil || l.DroneID != b.DroneID || boot.String() != b.BootID {
		return "drone_id and boot_id must match the batch"
	}
	l.BootID = b.BootID
	switch {
	case l.Seq > math.MaxInt64:
		return "seq out of range"
	case l.TS.After(limit):
		return "ts is too far in the future"
	case !l.Source.Valid():
		return fmt.Sprintf("unknown source %q", l.Source)
	case !validLevel(l.Level):
		return fmt.Sprintf("unknown level %q", l.Level)
	case len(l.Message) > maxMessageLen || strings.ContainsRune(l.Message, 0):
		return "message too long or contains NUL"
	case len(l.FirmwareVer) > maxFirmware || strings.ContainsRune(l.FirmwareVer, 0):
		return "firmware_ver too long or contains NUL"
	case !validFlowID(l.FlowID):
		return "flow_id must be at most 16 hex digits"
	case l.Location != nil && (!inRange(l.Location.Lat, -90, 90) || !inRange(l.Location.Lon, -180, 180)):
		return "location out of range"
	}
	return ""
}

func validLevel(l contracts.Level) bool {
	_, ok := l.Rank()
	return ok
}

func validFlowID(s string) bool {
	if len(s) > maxFlowIDLen {
		return false
	}
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// inRange is false for NaN as well as for values outside [lo, hi].
func inRange(v, lo, hi float64) bool { return v >= lo && v <= hi }
