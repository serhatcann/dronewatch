package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"dronewatch/internal/agent"
	"dronewatch/internal/agent/kbridge"
	"dronewatch/internal/agent/shipper"
	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/server/ingest"
	"dronewatch/internal/sim"
)

// The simulator's real agent, with the simulator's flight model, must send batches that pass the
// server's own decoder: the contract test between the two sides of the ingest API.
func TestSimulatedDroneShipsBatchesTheServerAccepts(t *testing.T) {
	var (
		mu      sync.Mutex
		batches []*contracts.IngestBatch
	)
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC) // the fake clock's time, and the decoder's "now"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, rerr := ingest.Decode(w, r, now)
		if rerr != nil {
			t.Errorf("server rejected the simulator's batch: %v", rerr)
			http.Error(w, rerr.Msg, rerr.Status)
			return
		}
		mu.Lock()
		batches = append(batches, b)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	clk := clock.NewFake(now)
	bootID := uuid.Must(uuid.NewV7()).String()
	a := agent.New(agent.Config{
		DroneID: "drn-0001", BootID: bootID, FirmwareVer: firmwareVer,
		ReportInterval: reportInterval,
		Shipper:        shipper.Config{URL: srv.URL, Client: srv.Client()},
	}, &kernelLines{}, sim.NewDrone(42, 1, true), clk, nil)

	a.Poll(clk.Now()) // starts the source's clock and samples frame 1
	a.Flush(t.Context())
	for range 3 {
		now = clk.Advance(reportInterval)
		a.Poll(now)
		a.Flush(t.Context())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(batches) != 4 {
		t.Fatalf("server got %d batches; want 4", len(batches))
	}
	logSeqs := map[uint64]bool{}
	var frameSeqs []uint64
	for _, b := range batches {
		for _, f := range b.Telemetry {
			frameSeqs = append(frameSeqs, f.Seq)
		}
		for _, l := range b.Logs {
			if logSeqs[l.Seq] {
				t.Errorf("log seq %d sent twice: the idempotency key must be unique within a boot", l.Seq)
			}
			logSeqs[l.Seq] = true
		}
	}
	// One frame per poll, each flushed at once: four frames, each sent once, in order.
	if fmt.Sprint(frameSeqs) != "[1 2 3 4]" {
		t.Errorf("telemetry seqs sent = %v; want [1 2 3 4]", frameSeqs)
	}
	if len(logSeqs) == 0 {
		t.Error("no logs were sent")
	}
}

// kernelLines stands in for kmod: every Read returns one kernel event of each level, with
// kernel-style messages, flow IDs and error codes.
type kernelLines struct{ seq uint32 }

func (k *kernelLines) Read(now time.Time, dst []kbridge.KEvent) int {
	n := 0
	for lvl := kbridge.KLvlEmerg; lvl <= kbridge.KLvlDebug && n < len(dst); lvl++ {
		k.seq++
		dst[n] = kbridge.KEvent{TimestampNS: uint64(now.UnixNano()), FlowID: 0xa1b2c3d4, Seq: k.seq,
			ErrorCode: -5, Level: lvl, Message: fmt.Sprintf("esc2: overcurrent trip, retry %d", k.seq)}
		n++
	}
	return n
}
