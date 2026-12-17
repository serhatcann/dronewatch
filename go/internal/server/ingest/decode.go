// Package ingest serves POST /v1/ingest (§3.2).
package ingest

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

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

// Decode reads an optionally gzipped JSON batch and validates it. The body is bounded twice
// (house rule 2): 1 MiB from the network and 8 MiB out of gunzip, against zip bombs.
func Decode(w http.ResponseWriter, r *http.Request) (*contracts.IngestBatch, *RequestError) {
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
	if rerr := Validate(&b); rerr != nil {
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

// Validate checks what storage depends on: the identity of every record, the batch limits, and
// the enums the database constrains. Range and timestamp checks arrive in Phase 3.
func Validate(b *contracts.IngestBatch) *RequestError {
	if b.DroneID == "" {
		return badRequest("drone_id is required")
	}
	if _, err := uuid.Parse(b.BootID); err != nil {
		return badRequest("boot_id must be a UUID")
	}
	if len(b.Telemetry) > contracts.MaxFramesPerBatch || len(b.Logs) > contracts.MaxLogsPerBatch {
		return badRequest("at most %d frames and %d logs per batch", contracts.MaxFramesPerBatch, contracts.MaxLogsPerBatch)
	}
	for i, f := range b.Telemetry {
		if !f.OpStatus.Valid() {
			return badRequest("telemetry[%d]: unknown op_status %q", i, f.OpStatus)
		}
	}
	for i, l := range b.Logs {
		if l.DroneID != b.DroneID || l.BootID != b.BootID {
			return badRequest("logs[%d]: drone_id and boot_id must match the batch", i)
		}
		if _, ok := l.Level.Rank(); !ok {
			return badRequest("logs[%d]: unknown level %q", i, l.Level)
		}
		if !l.Source.Valid() {
			return badRequest("logs[%d]: unknown source %q", i, l.Source)
		}
	}
	return nil
}
