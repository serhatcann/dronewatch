package contracts

import (
	"bytes"
	"encoding/json"
	"testing"
)

// The §3.2 request example (without "stats", which arrives in Phase 3). Strict decoding fails
// if a Go field name or tag has drifted from the contract.
const ingestExample = `{
  "batch_id": "0193e0a4-7b1c-7cc2-9d1e-3f5a6b7c8d9e", "drone_id": "drn-0042", "boot_id": "0193e0a4-0000-7000-8000-000000000001", "sent_at": "2026-12-16T10:00:02.120Z",
  "telemetry": [{
    "seq": 812, "ts": "2026-12-16T10:00:02.000Z",
    "lat": 52.3702, "lon": 4.8952, "alt_m": 120.5,
    "battery_pct": 76.2, "signal_dbm": -67, "motor_temp_c": 54.1,
    "op_status": "IN_FLIGHT", "reporting_interval_ms": 2000
  }],
  "logs": [{
    "drone_id": "drn-0042", "boot_id": "0193e0a4-0000-7000-8000-000000000001", "seq": 10293, "ts": "2026-12-16T10:00:01.734Z",
    "source": "kernel", "level": "ERROR", "message": "esc2: overcurrent trip, retry 1",
    "error_code": -5, "flow_id": "00000000a1b2c3d4", "kernel_seq": 99812,
    "location": { "lat": 52.3702, "lon": 4.8952 }, "firmware_ver": "1.4.2"
  }]
}`

func TestIngestBatchMatchesContractExample(t *testing.T) {
	var b IngestBatch
	dec := json.NewDecoder(bytes.NewReader([]byte(ingestExample)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		t.Fatalf("the §3.2 example doesn't decode strictly: %v", err)
	}
	f, l := b.Telemetry[0], b.Logs[0]
	if f.Seq != 812 || f.SignalDBM != -67 || f.OpStatus != OpInFlight {
		t.Errorf("telemetry frame = %+v", f)
	}
	if l.Level != LevelError || l.FlowID != "00000000a1b2c3d4" || *l.KernelSeq != 99812 || l.Location.Lat != 52.3702 {
		t.Errorf("log record = %+v", l)
	}
}
