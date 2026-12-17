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
	"strings"
	"sync"
	"testing"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/server/store"
)

const bootID = "0193e0a4-0000-7000-8000-000000000001"

var now = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

func validBatch() contracts.IngestBatch {
	return contracts.IngestBatch{
		DroneID: "drn-0001", BootID: bootID, SentAt: now,
		Telemetry: []contracts.TelemetryFrame{{Seq: 1, TS: now, Lat: 52.37, Lon: 4.89, AltM: 120, BatteryPct: 80,
			SignalDBM: -65, MotorTempC: 45, OpStatus: contracts.OpInFlight, ReportingIntervalMS: 2000}},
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
	if _, rerr := Decode(httptest.NewRecorder(), request(gzipped(t, raw), true), now); rerr != nil {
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
		if _, rerr := Decode(httptest.NewRecorder(), c.req, now); rerr == nil || rerr.Status != c.want {
			t.Errorf("%s: got %v; want %d", c.name, rerr, c.want)
		}
	}
}

func TestValidate(t *testing.T) {
	cases := map[string]func(b *contracts.IngestBatch){
		"no drone_id":               func(b *contracts.IngestBatch) { b.DroneID = "" },
		"drone_id with a slash":     func(b *contracts.IngestBatch) { b.DroneID = "drn/1"; b.Logs[0].DroneID = "drn/1" },
		"drone_id too long":         func(b *contracts.IngestBatch) { b.DroneID = strings.Repeat("d", 65); b.Logs[0].DroneID = b.DroneID },
		"boot_id not a UUID":        func(b *contracts.IngestBatch) { b.BootID = "boot-1" },
		"too many logs":             func(b *contracts.IngestBatch) { b.Logs = make([]contracts.LogRecord, 1001) },
		"too many frames":           func(b *contracts.IngestBatch) { b.Telemetry = make([]contracts.TelemetryFrame, 101) },
		"unknown op_status":         func(b *contracts.IngestBatch) { b.Telemetry[0].OpStatus = "HOVERING" },
		"log for another drone":     func(b *contracts.IngestBatch) { b.Logs[0].DroneID = "drn-0002" },
		"log for another run":       func(b *contracts.IngestBatch) { b.Logs[0].BootID = "0193e0a4-0000-7000-8000-000000000002" },
		"unknown level":             func(b *contracts.IngestBatch) { b.Logs[0].Level = "TRACE" },
		"unknown source":            func(b *contracts.IngestBatch) { b.Logs[0].Source = "firmware" },
		"frame ts too far ahead":    func(b *contracts.IngestBatch) { b.Telemetry[0].TS = now.Add(6 * time.Minute) },
		"log ts too far ahead":      func(b *contracts.IngestBatch) { b.Logs[0].TS = now.Add(6 * time.Minute) },
		"latitude 91":               func(b *contracts.IngestBatch) { b.Telemetry[0].Lat = 91 },
		"longitude -181":            func(b *contracts.IngestBatch) { b.Telemetry[0].Lon = -181 },
		"battery 101 %":             func(b *contracts.IngestBatch) { b.Telemetry[0].BatteryPct = 101 },
		"battery below 0":           func(b *contracts.IngestBatch) { b.Telemetry[0].BatteryPct = -1 },
		"signal above 0 dBm":        func(b *contracts.IngestBatch) { b.Telemetry[0].SignalDBM = 10 },
		"motor 1000 C":              func(b *contracts.IngestBatch) { b.Telemetry[0].MotorTempC = 1000 },
		"altitude 100 km":           func(b *contracts.IngestBatch) { b.Telemetry[0].AltM = 100_000 },
		"interval 0":                func(b *contracts.IngestBatch) { b.Telemetry[0].ReportingIntervalMS = 0 },
		"interval one hour":         func(b *contracts.IngestBatch) { b.Telemetry[0].ReportingIntervalMS = 3_600_000 },
		"frame seq beyond BIGINT":   func(b *contracts.IngestBatch) { b.Telemetry[0].Seq = 1 << 63 },
		"log seq beyond BIGINT":     func(b *contracts.IngestBatch) { b.Logs[0].Seq = 1 << 63 },
		"NUL in a message":          func(b *contracts.IngestBatch) { b.Logs[0].Message = "esc2\x00overcurrent" },
		"NUL in firmware_ver":       func(b *contracts.IngestBatch) { b.Logs[0].FirmwareVer = "1.4\x002" },
		"message of 2 KiB":          func(b *contracts.IngestBatch) { b.Logs[0].Message = strings.Repeat("x", 2048) },
		"flow_id not hex":           func(b *contracts.IngestBatch) { b.Logs[0].FlowID = "xyz" },
		"flow_id longer than a u64": func(b *contracts.IngestBatch) { b.Logs[0].FlowID = strings.Repeat("a", 17) },
		"log location out of range": func(b *contracts.IngestBatch) { b.Logs[0].Location = &contracts.Location{Lat: 95} },
	}
	for name, mutate := range cases {
		b := validBatch()
		mutate(&b)
		if rerr := Validate(&b, now); rerr == nil {
			t.Errorf("%s: accepted; want 400", name)
		}
	}

	// Boundary values and a ts inside the allowed skew are fine.
	b := validBatch()
	b.Telemetry[0].TS = now.Add(4 * time.Minute)
	b.Telemetry[0].Lat, b.Telemetry[0].Lon, b.Telemetry[0].BatteryPct, b.Telemetry[0].SignalDBM = -90, 180, 0, -200
	b.Logs[0].FlowID = "00000000a1b2c3d4"
	if rerr := Validate(&b, now); rerr != nil {
		t.Errorf("valid batch at the limits rejected: %v", rerr)
	}
}

// Boot IDs are compared as text by the ordering rule, so Validate canonicalises them.
func TestValidateCanonicalisesBootID(t *testing.T) {
	b := validBatch()
	upper := strings.ToUpper(bootID)
	b.BootID, b.Logs[0].BootID = upper, bootID
	if rerr := Validate(&b, now); rerr != nil {
		t.Fatalf("rejected: %v", rerr)
	}
	if b.BootID != bootID || b.Logs[0].BootID != bootID {
		t.Errorf("boot_id = %q, log boot_id = %q; want %q", b.BootID, b.Logs[0].BootID, bootID)
	}
}

type fakeStore struct{ err error }

func (f fakeStore) Ingest(_ context.Context, b *contracts.IngestBatch, _ time.Time) (store.IngestResult, error) {
	if f.err != nil {
		return store.IngestResult{}, f.err
	}
	return store.IngestResult{NewLogs: b.Logs, Drone: &contracts.DroneView{ID: b.DroneID}}, nil
}

type fakePublisher struct {
	mu     sync.Mutex
	events []contracts.Event
}

func (p *fakePublisher) Publish(events []contracts.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, events...)
}

func serve(t *testing.T, s fakeStore, p *fakePublisher) *httptest.ResponseRecorder {
	h := NewHandler(s, p, clock.NewFake(now), slog.New(slog.NewTextHandler(io.Discard, nil)), 4, time.Second)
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
	if len(types) != 2 || types[0] != contracts.EventLog || types[1] != contracts.EventDroneState {
		t.Errorf("published %v; want [log drone_state]", types)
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

// gatedStore blocks every Ingest until release is closed, so a test can hold slots.
type gatedStore struct {
	started chan struct{}
	release chan struct{}
}

func (g gatedStore) Ingest(ctx context.Context, b *contracts.IngestBatch, at time.Time) (store.IngestResult, error) {
	g.started <- struct{}{}
	select {
	case <-g.release:
	case <-ctx.Done():
		return store.IngestResult{}, ctx.Err()
	}
	return fakeStore{}.Ingest(ctx, b, at)
}

func TestHandlerShedsWithoutWaitingWhenEverySlotIsTaken(t *testing.T) {
	g := gatedStore{started: make(chan struct{}, 2), release: make(chan struct{})}
	h := NewHandler(g, &fakePublisher{}, clock.NewFake(now), slog.New(slog.NewTextHandler(io.Discard, nil)), 2, time.Minute)
	body := gzipped(t, mustJSON(t, validBatch()))

	// Two requests take both slots and stay inside the store.
	done := make(chan int, 2)
	for range 2 {
		go func() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, request(body, true))
			done <- w.Code
		}()
	}
	<-g.started
	<-g.started

	// A third is answered at once, with a Retry-After; it neither waits for a slot nor reaches the store.
	w := httptest.NewRecorder()
	answered := make(chan struct{})
	go func() { h.ServeHTTP(w, request(body, true)); close(answered) }()
	select {
	case <-answered:
	case <-time.After(2 * time.Second):
		t.Fatal("a request waited for a slot instead of being shed")
	}
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || h.Shed() != 1 {
		t.Errorf("got %d, Retry-After %q, shed %d; want 503 with Retry-After, shed 1", w.Code, w.Header().Get("Retry-After"), h.Shed())
	}

	// Once the slots free up, the same batch goes through.
	close(g.release)
	for range 2 {
		if code := <-done; code != http.StatusOK {
			t.Errorf("a held request finished with %d; want 200", code)
		}
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, request(body, true))
	if w.Code != http.StatusOK {
		t.Errorf("the retry got %d; want 200", w.Code)
	}
}

func TestHandlerRejectsABadTimestampAndNULBeforeTheStore(t *testing.T) {
	for name, mutate := range map[string]func(*contracts.IngestBatch){
		"future ts": func(b *contracts.IngestBatch) { b.Telemetry[0].TS = now.Add(time.Hour) },
		"NUL":       func(b *contracts.IngestBatch) { b.Logs[0].Message = "a\x00b" },
	} {
		b := validBatch()
		mutate(&b)
		h := NewHandler(fakeStore{err: errors.New("must not be called")}, &fakePublisher{}, clock.NewFake(now),
			slog.New(slog.NewTextHandler(io.Discard, nil)), 1, time.Second)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, request(gzipped(t, mustJSON(t, b)), true))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d; want 400", name, w.Code)
		}
	}
}
