package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"dronewatch/internal/agent/kbridge"
	"dronewatch/internal/contracts"
	"dronewatch/internal/server/ingest"
)

// The simulator's batches must pass the server's own decoder: the contract test between the two
// sides of §3.2.
func TestBatchesPassServerValidation(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	d := &drone{
		id:     "drn-0001",
		bootID: uuid.Must(uuid.NewV7()).String(),
		home:   contracts.Location{Lat: 52.3, Lon: 4.8},
		src:    kbridge.NewSyntheticSource(1, 5),
	}
	d.src.Read(now, d.events[:])

	for tick := 1; tick <= 3; tick++ {
		now = now.Add(2 * time.Second)
		b := d.buildBatch(now)
		body, err := encodeBatch(&b)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/ingest", bytes.NewReader(body))
		r.Header.Set("Content-Encoding", "gzip")
		got, rerr := ingest.Decode(httptest.NewRecorder(), r)
		if rerr != nil {
			t.Fatalf("tick %d: server rejected the batch: %v", tick, rerr)
		}
		if len(got.Telemetry) != 1 || got.Telemetry[0].Seq != uint64(tick) {
			t.Errorf("tick %d: telemetry %+v; want one frame with seq %d", tick, got.Telemetry, tick)
		}
		if len(got.Logs) != 10 { // 5 events/s for 2 s
			t.Fatalf("tick %d: %d logs; want 10", tick, len(got.Logs))
		}
		// Log seqs continue across batches: the idempotency key never repeats within a boot.
		if first := got.Logs[0].Seq; first != uint64((tick-1)*10+1) {
			t.Errorf("tick %d: first log seq %d; want %d", tick, first, (tick-1)*10+1)
		}
	}
}
