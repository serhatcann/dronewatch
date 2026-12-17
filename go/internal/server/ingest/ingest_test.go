package ingest

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/server/store"
)

const bootID = "0193e0a4-0000-7000-8000-000000000001"

func validBatch() contracts.IngestBatch {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	return contracts.IngestBatch{
		DroneID: "drn-0001", BootID: bootID, SentAt: now,
		Telemetry: []contracts.TelemetryFrame{{Seq: 1, TS: now, OpStatus: contracts.OpInFlight}},
		Logs: []contracts.LogRecord{{DroneID: "drn-0001", BootID: bootID, Seq: 1, TS: now,
			Source: contracts.SourceKernel, Level: contracts.LevelError, Message: "esc2: overcurrent trip"}},
	}
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, _ = gz.Write(data)
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func request(body []byte, gz bool) *http.Request {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/ingest", bytes.NewReader(body))
	if gz {
		r.Header.Set("Content-Encoding", "gzip")
	}
	return r
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecode(t *testing.T) {
	raw := mustJSON(t, validBatch())
	if _, rerr := Decode(httptest.NewRecorder(), request(gzipped(t, raw), true)); rerr != nil {
		t.Errorf("a valid gzip batch was rejected: %v", rerr)
	}

	// A zip bomb: 9 MiB of zeros compresses to ~9 KiB but expands past the 8 MiB limit.
	bomb := gzipped(t, bytes.Repeat([]byte{'0'}, 9<<20))
	cases := []struct {
		name string
		req  *http.Request
		want int
	}{
		{"zip bomb", request(bomb, true), http.StatusRequestEntityTooLarge},
		{"over the wire limit", request(make([]byte, contracts.MaxCompressedBody+1), false), http.StatusRequestEntityTooLarge},
		{"not gzip", request(raw, true), http.StatusBadRequest},
		{"not JSON", request([]byte("hello"), false), http.StatusBadRequest},
	}
	for _, c := range cases {
		if _, rerr := Decode(httptest.NewRecorder(), c.req); rerr == nil || rerr.Status != c.want {
			t.Errorf("%s: got %v; want %d", c.name, rerr, c.want)
		}
	}
}

func TestValidate(t *testing.T) {
	cases := map[string]func(b *contracts.IngestBatch){
		"no drone_id":           func(b *contracts.IngestBatch) { b.DroneID = "" },
		"boot_id not a UUID":    func(b *contracts.IngestBatch) { b.BootID = "boot-1" },
		"too many logs":         func(b *contracts.IngestBatch) { b.Logs = make([]contracts.LogRecord, 1001) },
		"unknown op_status":     func(b *contracts.IngestBatch) { b.Telemetry[0].OpStatus = "HOVERING" },
		"log for another drone": func(b *contracts.IngestBatch) { b.Logs[0].DroneID = "drn-0002" },
		"unknown level":         func(b *contracts.IngestBatch) { b.Logs[0].Level = "TRACE" },
		"unknown source":        func(b *contracts.IngestBatch) { b.Logs[0].Source = "firmware" },
	}
	for name, mutate := range cases {
		b := validBatch()
		mutate(&b)
		if rerr := Validate(&b); rerr == nil {
			t.Errorf("%s: accepted; want 400", name)
		}
	}
}

type fakeStore struct{ err error }

func (f fakeStore) Ingest(_ context.Context, b *contracts.IngestBatch, _ time.Time) (store.IngestResult, error) {
	if f.err != nil {
		return store.IngestResult{}, f.err
	}
	return store.IngestResult{BootID: b.BootID, NewLogs: b.Logs, NewFrames: b.Telemetry,
		Drone: contracts.DroneView{ID: b.DroneID}}, nil
}

type fakePublisher struct{ events []contracts.Event }

func (p *fakePublisher) Publish(events []contracts.Event) { p.events = append(p.events, events...) }

func serve(t *testing.T, s fakeStore, p *fakePublisher) *httptest.ResponseRecorder {
	h := &Handler{Store: s, Pub: p, Clock: clock.Real{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request(gzipped(t, mustJSON(t, validBatch())), true))
	return w
}

func TestHandlerPublishesNewRecords(t *testing.T) {
	p := &fakePublisher{}
	if w := serve(t, fakeStore{}, p); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var types []contracts.EventType
	for _, e := range p.events {
		types = append(types, e.Type)
	}
	if len(types) != 3 || types[0] != contracts.EventLog || types[1] != contracts.EventTelemetry || types[2] != contracts.EventDroneState {
		t.Errorf("published %v; want [log telemetry drone_state]", types)
	}
}

func TestHandlerAnswers503WhenStorageFails(t *testing.T) {
	p := &fakePublisher{}
	w := serve(t, fakeStore{err: errors.New("connection refused")}, p)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || len(p.events) != 0 {
		t.Errorf("got %d, Retry-After %q, %d events; want 503 with Retry-After and nothing published",
			w.Code, w.Header().Get("Retry-After"), len(p.events))
	}
}
