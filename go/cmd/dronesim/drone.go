package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"dronewatch/internal/agent/kbridge"
	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
)

const (
	reportInterval   = 2 * time.Second
	kernelRate       = 1.0 // synthetic kernel events per second
	firmwareVer      = "1.4.2"
	maxEventsPerTick = 256 // more are dropped at the source, as a full kernel ring drops them
)

// drone is one simulated drone and its agent: constant telemetry, synthetic kernel events, and
// one gzip POST per tick without retries.
type drone struct {
	id     string
	bootID string
	home   contracts.Location
	src    *kbridge.SyntheticSource
	events [maxEventsPerTick]kbridge.KEvent // reused on every tick
	telSeq uint64                           // per boot_id; part of the idempotency key
	logSeq uint64

	clock  clock.Clock
	client *http.Client
	url    string
	log    *slog.Logger
}

func (d *drone) run(ctx context.Context) {
	d.src.Read(d.clock.Now(), d.events[:]) // start the source's clock
	ticker := time.NewTicker(reportInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b := d.buildBatch(d.clock.Now())
			if err := d.ship(ctx, &b); err != nil && ctx.Err() == nil {
				d.log.Warn("batch lost", "drone_id", d.id, "logs", len(b.Logs), "err", err)
			}
		}
	}
}

// buildBatch takes the kernel events due since the last tick, turns each into a log record,
// and adds one telemetry frame.
func (d *drone) buildBatch(now time.Time) contracts.IngestBatch {
	n := d.src.Read(now, d.events[:])
	logs := make([]contracts.LogRecord, 0, n)
	for _, ev := range d.events[:n] {
		d.logSeq++
		logs = append(logs, d.kernelLog(ev))
	}
	d.telSeq++
	return contracts.IngestBatch{
		BatchID: uuid.Must(uuid.NewV7()).String(),
		DroneID: d.id,
		BootID:  d.bootID,
		SentAt:  now.UTC(),
		Telemetry: []contracts.TelemetryFrame{{
			Seq: d.telSeq, TS: now.UTC(), Lat: d.home.Lat, Lon: d.home.Lon, AltM: 120,
			BatteryPct: 80, SignalDBM: -65, MotorTempC: 45, OpStatus: contracts.OpInFlight,
			ReportingIntervalMS: int(reportInterval / time.Millisecond),
		}},
		Logs: logs,
	}
}

// kernelLog enriches a kernel event with the drone's identity, position and firmware (§3.1).
func (d *drone) kernelLog(ev kbridge.KEvent) contracts.LogRecord {
	kseq := ev.Seq
	loc := d.home
	return contracts.LogRecord{
		DroneID:     d.id,
		BootID:      d.bootID,
		Seq:         d.logSeq,
		TS:          time.Unix(0, int64(ev.TimestampNS)).UTC(),
		Source:      contracts.SourceKernel,
		Level:       ev.Level.Severity(),
		Message:     ev.Message,
		ErrorCode:   ev.ErrorCode,
		FlowID:      strconv.FormatUint(ev.FlowID, 16),
		KernelSeq:   &kseq,
		Location:    &loc,
		FirmwareVer: firmwareVer,
	}
}

func encodeBatch(b *contracts.IngestBatch) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if err := json.NewEncoder(gz).Encode(b); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ship sends one batch. Phase 1 doesn't retry: a failed batch is logged and lost.
func (d *drone) ship(ctx context.Context, b *contracts.IngestBatch) error {
	body, err := encodeBatch(b)
	if err != nil {
		return fmt.Errorf("encode batch: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096)) // drain, so the connection is reused
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("server answered %s: %s", resp.Status, bytes.TrimSpace(msg))
	}
	return nil
}
