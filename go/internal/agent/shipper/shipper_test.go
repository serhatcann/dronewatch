package shipper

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
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/server/ingest"
)

func testBatch() *contracts.IngestBatch {
	ts := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	kseq := uint32(7)
	return &contracts.IngestBatch{
		BatchID: "0198f0e2-6f2a-7c3e-8a52-0d9b1c2e3f40", DroneID: "drn-0042",
		BootID: "0198f0e2-0000-7000-8000-000000000001", SentAt: ts,
		Telemetry: []contracts.TelemetryFrame{{
			Seq: 1, TS: ts, Lat: 52.3, Lon: 4.8, AltM: 120, BatteryPct: 76, SignalDBM: -67,
			MotorTempC: 54, OpStatus: contracts.OpInFlight, ReportingIntervalMS: 2000,
		}},
		Logs: []contracts.LogRecord{{
			DroneID: "drn-0042", BootID: "0198f0e2-0000-7000-8000-000000000001", Seq: 1, TS: ts,
			Source: contracts.SourceKernel, Level: contracts.LevelError, Message: "esc2: overcurrent",
			ErrorCode: -5, FlowID: "a1b2", KernelSeq: &kseq, Location: &contracts.Location{Lat: 52.3, Lon: 4.8},
			FirmwareVer: "1.4.2",
		}},
	}
}

// server is a scripted ingest endpoint: each request gets the next handler in steps, and the last
// step repeats. It records every request body it receives.
type server struct {
	*httptest.Server
	mu     sync.Mutex
	bodies [][]byte
}

func newServer(t *testing.T, steps ...http.HandlerFunc) *server {
	t.Helper()
	s := &server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		i := min(len(s.bodies), len(steps)-1)
		s.bodies = append(s.bodies, body)
		s.mu.Unlock()
		steps[i](w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) received() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.bodies...)
}

func status(code int, headers ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte("answer " + http.StatusText(code)))
	}
}

// loseResponse stores nothing itself, but closes the connection without answering: to the client
// this is a lost response, and the server may or may not have processed the request.
func loseResponse(w http.ResponseWriter, _ *http.Request) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

func hang(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

type logCapture struct {
	mu    sync.Mutex
	lines []string
}

func (c *logCapture) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(writerFunc(func(p []byte) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.lines = append(c.lines, string(p))
	}), nil))
}

func (c *logCapture) all() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.lines, "")
}

type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) { f(p); return len(p), nil }

func fastShipper(url string, log *slog.Logger) *Shipper {
	return New(Config{
		URL: url, Client: &http.Client{}, AttemptTimeout: 100 * time.Millisecond,
		BackoffBase: time.Millisecond, BackoffMax: 5 * time.Millisecond, Log: log,
	})
}

func TestEncodeRoundTrip(t *testing.T) {
	want := testBatch()
	body, err := Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("not gzip: %v", err)
	}
	var got contracts.IngestBatch
	if err := json.NewDecoder(gz).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(&got, want) {
		t.Errorf("round trip changed the batch:\n got %+v\nwant %+v", got, *want)
	}

	// And the server's own decoder accepts it, as a gzip request.
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/ingest", bytes.NewReader(body))
	r.Header.Set("Content-Encoding", "gzip")
	if _, rerr := ingest.Decode(httptest.NewRecorder(), r, want.SentAt); rerr != nil {
		t.Fatalf("server rejected the encoded batch: %v", rerr)
	}
}

func TestBackoffIsFullJitterAndBounded(t *testing.T) {
	base, maxWait := 500*time.Millisecond, 30*time.Second
	cases := []struct {
		attempt int
		r       float64
		want    time.Duration
	}{
		{0, 0.999999, 500 * time.Millisecond},
		{0, 0, 0}, // full jitter: anywhere from zero to the ceiling
		{1, 0.5, 500 * time.Millisecond},
		{3, 1, 4 * time.Second},
		{6, 1, 30 * time.Second}, // 500ms·64 = 32 s, capped at 30 s
		{40, 1, 30 * time.Second},
		{1 << 30, 1, 30 * time.Second}, // no overflow
	}
	for _, c := range cases {
		got := Backoff(c.attempt, base, maxWait, c.r)
		if diff := got - c.want; diff < -time.Millisecond || diff > time.Millisecond {
			t.Errorf("Backoff(attempt %d, r %v) = %v; want %v", c.attempt, c.r, got, c.want)
		}
	}
}

// 503s, 429s, a timeout and a lost response in a row, and then success: the same bytes every time.
func TestRetriesTheSameBytesUntilAccepted(t *testing.T) {
	srv := newServer(t,
		status(http.StatusServiceUnavailable, "Retry-After", "1"),
		status(http.StatusTooManyRequests),
		hang,
		loseResponse,
		status(http.StatusBadGateway),
		status(http.StatusOK),
	)
	logs := &logCapture{}
	s := fastShipper(srv.URL, logs.logger())

	if err := s.Send(t.Context(), testBatch()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	got := srv.received()
	if len(got) != 6 {
		t.Fatalf("server saw %d requests; want 6", len(got))
	}
	for i, b := range got {
		if !bytes.Equal(b, got[0]) {
			t.Fatalf("attempt %d sent different bytes: the idempotency keys would change", i+1)
		}
	}
	st := s.Stats()
	if st.Attempts != 6 || st.Retries != 5 || st.Delivered != 1 || st.Rejected != 0 {
		t.Errorf("stats = %+v", st)
	}
	// One log line per failed attempt, none for the success.
	if n := strings.Count(logs.all(), "ingest attempt failed"); n != 5 {
		t.Errorf("%d failure lines logged; want 5\n%s", n, logs.all())
	}
}

func TestRetryAfterIsAFloorForTheWait(t *testing.T) {
	srv := newServer(t, status(http.StatusServiceUnavailable, "Retry-After", "1"), status(http.StatusOK))
	s := New(Config{
		URL: srv.URL, Client: &http.Client{}, BackoffBase: time.Millisecond, BackoffMax: 80 * time.Millisecond,
		Rand: func() float64 { return 0 }, // jitter alone would wait 0
	})
	start := time.Now()
	if err := s.Send(t.Context(), testBatch()); err != nil {
		t.Fatal(err)
	}
	// Retry-After: 1 s is clamped to BackoffMax, so a fleet can't be told to stall for an hour.
	if d := time.Since(start); d < 80*time.Millisecond {
		t.Errorf("retried after %v; want at least the 80 ms Retry-After floor", d)
	}
}

func TestRejectedBatchesAreDroppedNotRetried(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusForbidden} {
		srv := newServer(t, status(code), status(http.StatusOK))
		logs := &logCapture{}
		s := fastShipper(srv.URL, logs.logger())

		err := s.Send(t.Context(), testBatch())
		rej, ok := errors.AsType[*RejectedError](err)
		if !ok || rej.Status != code {
			t.Fatalf("%d: Send returned %v; want a RejectedError", code, err)
		}
		if n := len(srv.received()); n != 1 {
			t.Errorf("%d: %d attempts; want exactly 1", code, n)
		}
		if st := s.Stats(); st.Rejected != 1 || st.Delivered != 0 {
			t.Errorf("%d: stats %+v", code, st)
		}
		if !strings.Contains(logs.all(), "level=ERROR") {
			t.Errorf("%d: no ERROR line logged:\n%s", code, logs.all())
		}
	}
}

func TestSendStopsWhenContextEnds(t *testing.T) {
	srv := newServer(t, status(http.StatusServiceUnavailable))
	s := New(Config{
		URL: srv.URL, Client: &http.Client{}, BackoffBase: time.Hour, BackoffMax: time.Hour,
		Rand: func() float64 { return 0.99 }, // a very long wait
	})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := s.Send(ctx, testBatch())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Send = %v; want the context's error", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Send took %v to notice the cancelled context", d)
	}
}

// A connection that refuses is a network error like any other: retried until it works.
func TestRetriesWhenTheServerIsDown(t *testing.T) {
	srv := newServer(t, status(http.StatusOK))
	url := srv.URL
	srv.Close() // nothing listens on this address now

	s := fastShipper(url, nil)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if err := s.Send(ctx, testBatch()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Send = %v; want it to keep retrying until cancelled", err)
	}
	if s.Stats().Attempts < 3 {
		t.Errorf("only %d attempts in 50 ms", s.Stats().Attempts)
	}
}
