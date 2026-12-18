package contracts

import (
	"bytes"
	"encoding/json"
	"testing"
)

// A full ingest request, as documented for the API. Strict decoding fails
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
		t.Fatalf("the ingest example doesn't decode strictly: %v", err)
	}
	f, l := b.Telemetry[0], b.Logs[0]
	if f.Seq != 812 || f.SignalDBM != -67 || f.OpStatus != OpInFlight {
		t.Errorf("telemetry frame = %+v", f)
	}
	if l.Level != LevelError || l.FlowID != "00000000a1b2c3d4" || *l.KernelSeq != 99812 || l.Location.Lat != 52.3702 {
		t.Errorf("log record = %+v", l)
	}
}

// The documented command requests and responses decode strictly into their Go types.
func TestCommandTypesMatchContractExamples(t *testing.T) {
	strict := func(example string, v any) {
		t.Helper()
		dec := json.NewDecoder(bytes.NewReader([]byte(example)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			t.Errorf("%s doesn't decode strictly: %v", example, err)
		}
	}
	var create CreateCommandRequest
	strict(`{"type":"SET_REPORTING_INTERVAL","params":{"interval_s":5}}`, &create)
	var p SetReportingIntervalParams
	strict(string(create.Params), &p)
	if create.Type != CommandSetReportingInterval || p.IntervalS == nil || *p.IntervalS != 5 {
		t.Errorf("create request = %+v, params %+v", create, p)
	}

	var ack CommandAck
	strict(`{"status":"DELIVERED","error":null,"ts":"2026-12-16T10:00:02.120Z"}`, &ack)
	if ack.Status != CommandDelivered || ack.Error != nil || ack.TS.IsZero() {
		t.Errorf("ack = %+v", ack)
	}

	var list AgentCommandList
	strict(`{"commands":[{"id":"0193e0a4-0000-7000-8000-0000000000c1","type":"RETURN_TO_BASE","params":{},
		"created_at":"2026-12-16T10:00:00Z","expires_at":"2026-12-16T10:00:30Z"}]}`, &list)
	if len(list.Commands) != 1 || list.Commands[0].Type != CommandReturnToBase {
		t.Errorf("poll response = %+v", list)
	}
}
