package agent

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"dronewatch/internal/agent/kbridge"
	"dronewatch/internal/agent/queue"
	"dronewatch/internal/agent/shipper"
	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/server/ingest"
)

const (
	testDrone = "drn-0042"
	testBoot  = "0198f0e2-0000-7000-8000-000000000001"
)

var t0 = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

// scriptedSource emits whatever the test queues: one chunk of events per Read.
type scriptedSource struct {
	mu     sync.Mutex
	chunks [][]kbridge.KEvent
}

func (s *scriptedSource) push(evs ...kbridge.KEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chunks = append(s.chunks, evs)
}

func (s *scriptedSource) Read(_ time.Time, dst []kbridge.KEvent) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.chunks) == 0 {
		return 0
	}
	n := copy(dst, s.chunks[0])
	s.chunks = s.chunks[1:]
	return n
}

func (s *scriptedSource) pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.chunks)
}

type fakeEnv struct{}

func (fakeEnv) Location() contracts.Location { return contracts.Location{Lat: 52.3, Lon: 4.8} }
func (fakeEnv) Telemetry(time.Time) contracts.TelemetryFrame {
	return contracts.TelemetryFrame{
		Lat: 52.3, Lon: 4.8, AltM: 120, BatteryPct: 80, SignalDBM: -65, MotorTempC: 45, OpStatus: contracts.OpInFlight,
	}
}

func kev(seq uint32, lvl kbridge.KLevel, msg string) kbridge.KEvent {
	return kbridge.KEvent{
		TimestampNS: uint64(t0.UnixNano()) + uint64(seq), FlowID: 0xa1b2c3d4 + uint64(seq), Seq: seq,
		ErrorCode: -5, Level: lvl, Message: msg,
	}
}

func newTestAgent(cfg Config, src kbridge.Source, clk clock.Clock, base *slog.Logger) *Agent {
	cfg.DroneID, cfg.BootID, cfg.FirmwareVer = testDrone, testBoot, "1.4.2"
	if cfg.Shipper.Client == nil {
		cfg.Shipper.Client = &http.Client{}
	}
	return New(cfg, src, fakeEnv{}, clk, base)
}

func TestKernelEventsAreEnrichedIntoSelfContainedLogs(t *testing.T) {
	src := &scriptedSource{}
	src.push(kev(1, kbridge.KLvlErr, "esc2: overcurrent trip"), kev(2, kbridge.KLvlInfo, "radio: link ok"), kev(3, kbridge.KLvlEmerg, "panic"))
	a := newTestAgent(Config{}, src, clock.NewFake(t0), nil)

	a.Poll(t0)
	b, more := a.assemble(t0)
	if b == nil || more {
		t.Fatalf("assemble returned %v, more=%v", b, more)
	}
	if b.DroneID != testDrone || b.BootID != testBoot || len(b.Logs) != 3 || len(b.Telemetry) != 1 {
		t.Fatalf("batch = %+v", b)
	}
	// High lane first: the ERROR and the CRITICAL (from EMERG) come before the INFO.
	wantMsgs := []string{"esc2: overcurrent trip", "panic", "radio: link ok"}
	wantLevels := []contracts.Level{contracts.LevelError, contracts.LevelCritical, contracts.LevelInfo}
	for i, l := range b.Logs {
		if l.Message != wantMsgs[i] || l.Level != wantLevels[i] {
			t.Errorf("log %d = %s %q; want %s %q", i, l.Level, l.Message, wantLevels[i], wantMsgs[i])
		}
		if l.DroneID != testDrone || l.BootID != testBoot || l.FirmwareVer != "1.4.2" || l.Source != contracts.SourceKernel {
			t.Errorf("log %d identity: %+v", i, l)
		}
		if l.Location == nil || l.Location.Lat != 52.3 || l.KernelSeq == nil || l.FlowID == "" {
			t.Errorf("log %d is not self-contained: %+v", i, l)
		}
	}
	first := b.Logs[0]
	if *first.KernelSeq != 1 || first.FlowID != "a1b2c3d5" || first.ErrorCode != -5 {
		t.Errorf("kernel fields not carried over: %+v", first)
	}
	seen := map[uint64]bool{}
	for _, l := range b.Logs {
		if l.Seq == 0 || seen[l.Seq] {
			t.Errorf("log seq %d is zero or repeated", l.Seq)
		}
		seen[l.Seq] = true
	}
	f := b.Telemetry[0]
	if f.Seq != 1 || !f.TS.Equal(t0) || f.ReportingIntervalMS != 2000 {
		t.Errorf("telemetry frame = %+v", f)
	}
}

func TestAgentLogLinesShipAsAgentRecords(t *testing.T) {
	var out bytes.Buffer
	base := slog.New(slog.NewTextHandler(&out, nil))
	a := newTestAgent(Config{}, &scriptedSource{}, clock.NewFake(t0), base)

	log := a.Logger().With("component", "test")
	log.Debug("too quiet to ship")
	log.Info("started", "attempt", 3, "k", "v")
	log.Error("it broke", "err", fmt.Errorf("boom"))

	b, _ := a.assemble(t0)
	if b == nil || len(b.Logs) != 2 {
		t.Fatalf("batch = %+v; want the INFO and the ERROR, not the DEBUG", b)
	}
	if got := b.Logs[0]; got.Level != contracts.LevelError || got.Message != "it broke component=test err=boom" || got.Source != contracts.SourceAgent {
		t.Errorf("ERROR record = %+v", got)
	}
	if got := b.Logs[1]; got.Message != "started component=test attempt=3 k=v" || got.Level != contracts.LevelInfo || got.KernelSeq != nil || got.FlowID != "" {
		t.Errorf("INFO record = %+v", got)
	}
	if !strings.Contains(out.String(), "drone_id=drn-0042") || !strings.Contains(out.String(), "started") {
		t.Errorf("the process logger didn't get the line with the drone's id:\n%s", out.String())
	}
}

// Whatever the agent assembles must pass the server's own decoder: the contract between them.
func TestAssembledBatchesPassServerValidation(t *testing.T) {
	src := &scriptedSource{}
	a := newTestAgent(Config{}, src, clock.NewFake(t0), nil)
	for tick := range 3 {
		src.push(kev(uint32(tick*2+1), kbridge.KLvlErr, "e"), kev(uint32(tick*2+2), kbridge.KLvlDebug, "d"))
		now := t0.Add(time.Duration(tick) * 2 * time.Second)
		a.Poll(now)
		a.Logger().Warn("something", "n", tick)
		b, _ := a.assemble(now)
		body, err := shipper.Encode(b)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/ingest", bytes.NewReader(body))
		r.Header.Set("Content-Encoding", "gzip")
		got, rerr := ingest.Decode(httptest.NewRecorder(), r, t0)
		if rerr != nil {
			t.Fatalf("tick %d: server rejected the batch: %v", tick, rerr)
		}
		if len(got.Logs) != 3 || len(got.Telemetry) != 1 || got.Telemetry[0].Seq != uint64(tick+1) {
			t.Fatalf("tick %d: %d logs, telemetry %+v", tick, len(got.Logs), got.Telemetry)
		}
	}
}

func TestBatchLimitsAndHighLaneFirst(t *testing.T) {
	src := &scriptedSource{}
	a := newTestAgent(Config{Queue: queue.Config{HighCap: 300, NormalCap: 2000}}, src, clock.NewFake(t0), nil)

	// 1200 INFO, then 300 ERROR, read 150 events per poll.
	seq := uint32(0)
	for chunk := range 10 {
		var evs []kbridge.KEvent
		for range 150 {
			seq++
			lvl := kbridge.KLvlInfo
			if chunk >= 8 {
				lvl = kbridge.KLvlErr
			}
			evs = append(evs, kev(seq, lvl, "event"))
		}
		src.push(evs...)
		a.Poll(t0)
	}

	var batches []*contracts.IngestBatch
	for {
		b, more := a.assemble(t0)
		if b == nil {
			break
		}
		batches = append(batches, b)
		if !more {
			break
		}
	}
	if len(batches) != 3 {
		t.Fatalf("%d batches; want 3 (1500 logs at 500 each)", len(batches))
	}
	errs := 0
	for i, b := range batches {
		if len(b.Logs) > 500 {
			t.Errorf("batch %d has %d logs", i, len(b.Logs))
		}
		for _, l := range b.Logs {
			if l.Level == contracts.LevelError {
				errs++
				if i > 0 {
					t.Errorf("an ERROR in batch %d: the high lane must be drained before any INFO", i)
				}
			}
		}
	}
	if errs != 300 {
		t.Errorf("%d ERRORs shipped; want 300", errs)
	}
}

// Agent messages are cut to a bounded length, never in the middle of a UTF-8 character.
func TestLongMessagesAreTruncatedOnACharacterBoundary(t *testing.T) {
	a := newTestAgent(Config{}, &scriptedSource{}, clock.NewFake(t0), nil)
	a.Logger().Error(strings.Repeat("é", 1000))
	b, _ := a.assemble(t0)
	msg := b.Logs[0].Message
	if len(msg) > maxMessage || strings.Trim(msg, "é") != "" {
		t.Fatalf("message of %d bytes was not cut cleanly", len(msg))
	}
}

func TestTelemetryShipsNewestFirstThenBackfills(t *testing.T) {
	a := newTestAgent(Config{}, &scriptedSource{}, clock.NewFake(t0), nil)
	for i := range 400 { // one frame per 2 s; the buffer keeps the newest 300 (101..400)
		a.Poll(t0.Add(time.Duration(i) * 2 * time.Second))
	}
	if st := a.Stats(); st.TelemetryQueued != 300 || st.TelemetryDropped != 100 {
		t.Fatalf("buffered %d, dropped %d; want 300 and 100", st.TelemetryQueued, st.TelemetryDropped)
	}
	var spans [][2]uint64
	for {
		b, more := a.assemble(t0)
		if b == nil {
			break
		}
		for i := 1; i < len(b.Telemetry); i++ {
			if b.Telemetry[i].Seq != b.Telemetry[i-1].Seq+1 {
				t.Fatalf("batch frames out of order: %v", b.Telemetry)
			}
		}
		spans = append(spans, [2]uint64{b.Telemetry[0].Seq, b.Telemetry[len(b.Telemetry)-1].Seq})
		if !more {
			break
		}
	}
	want := [][2]uint64{{301, 400}, {201, 300}, {101, 200}}
	if fmt.Sprint(spans) != fmt.Sprint(want) {
		t.Errorf("batches carried seq %v; want %v", spans, want)
	}
}

func TestDropReportIsRateLimitedAndOnlyWhenSomethingWasDropped(t *testing.T) {
	src := &scriptedSource{}
	clk := clock.NewFake(t0)
	a := newTestAgent(Config{Queue: queue.Config{HighCap: 8, NormalCap: 10}}, src, clk, nil)
	count := func() (n int) {
		b, _ := a.assemble(clk.Now())
		if b == nil {
			return 0
		}
		for _, l := range b.Logs {
			if l.Source == contracts.SourceAgent && strings.HasPrefix(l.Message, "agent dropped records") {
				n++
			}
		}
		return n
	}

	a.Poll(clk.Now())
	if n := count(); n != 0 {
		t.Fatalf("a quiet agent reported drops (%d)", n)
	}

	var evs []kbridge.KEvent
	for i := range 50 {
		evs = append(evs, kev(uint32(i+1), kbridge.KLvlDebug, "noise"))
	}
	src.push(evs...)
	clk.Advance(time.Second)
	a.Poll(clk.Now()) // 5 DEBUG admitted, 45 dropped
	if n := count(); n != 0 {
		t.Fatalf("a report 1 s after the last one (%d); want none before 10 s", n)
	}
	src.push(evs...)
	clk.Advance(time.Second)
	a.Poll(clk.Now()) // 5 more admitted, 45 more dropped
	clk.Advance(9 * time.Second)
	b, _ := a.assemble(clk.Now()) // 11 s since the first window opened: the report is due
	var report string
	n := 0
	for _, l := range b.Logs {
		if strings.HasPrefix(l.Message, "agent dropped records") {
			n++
			report = l.Message
		}
	}
	if n != 1 || !strings.Contains(report, "debug=90") || !strings.Contains(report, "error=0") {
		t.Fatalf("%d drop reports, last %q; want exactly one counting both bursts, debug=90", n, report)
	}

	// No more drops: no more reports, however long we wait.
	clk.Advance(time.Minute)
	a.Poll(clk.Now())
	b, _ = a.assemble(clk.Now())
	if b != nil {
		for _, l := range b.Logs {
			if strings.HasPrefix(l.Message, "agent dropped records") {
				t.Fatalf("repeated report without new drops: %q", l.Message)
			}
		}
	}
}

// The bug this guards against: a report sent through the queue was shed whenever the normal lane
// was full (during an outage, say), and its counts were lost with it.
func TestDropReportShipsEvenWhenTheQueueIsFull(t *testing.T) {
	src := &scriptedSource{}
	clk := clock.NewFake(t0)
	a := newTestAgent(Config{Queue: queue.Config{HighCap: 8, NormalCap: 10}}, src, clk, nil)
	a.assemble(clk.Now()) // opens the first report window

	// Nothing is drained for a minute, as in an outage: the normal lane fills up with INFO.
	for i := range 60 {
		src.push(kev(uint32(i+1), kbridge.KLvlInfo, "link ok"), kev(uint32(i+1001), kbridge.KLvlInfo, "link ok"))
		clk.Advance(time.Second)
		a.Poll(clk.Now())
	}
	if _, normal := a.q.Len(); normal != 10 {
		t.Fatalf("normal lane holds %d; want it full (10)", normal)
	}

	b, _ := a.assemble(clk.Now())
	last := b.Logs[len(b.Logs)-1]
	if !strings.HasPrefix(last.Message, "agent dropped records") || !strings.Contains(last.Message, "info=110") ||
		last.Level != contracts.LevelWarn || last.Source != contracts.SourceAgent {
		t.Fatalf("last record = %s %q; want a WARN drop report counting info=110", last.Level, last.Message)
	}
}

func TestHighLaneOverflowIsReportedAsCritical(t *testing.T) {
	src := &scriptedSource{}
	a := newTestAgent(Config{Queue: queue.Config{HighCap: 10, NormalCap: 10}}, src, clock.NewFake(t0), nil)
	var evs []kbridge.KEvent
	for i := range 25 {
		evs = append(evs, kev(uint32(i+1), kbridge.KLvlErr, "overcurrent"))
	}
	src.push(evs...)
	a.Poll(t0)

	b, _ := a.assemble(t0)
	var loss []contracts.LogRecord
	errs := 0
	for _, l := range b.Logs {
		switch l.Level {
		case contracts.LevelCritical:
			loss = append(loss, l)
		case contracts.LevelError:
			errs++
		}
	}
	if errs != 10 || len(loss) != 1 {
		t.Fatalf("%d ERRORs and %d CRITICALs; want the newest 10 ERRORs and one drop report", errs, len(loss))
	}
	if !strings.Contains(loss[0].Message, "error=15") || loss[0].Source != contracts.SourceAgent {
		t.Errorf("drop report = %+v", loss[0])
	}

	// It is announced once: with no further loss, later batches have no such record.
	src.push(kev(100, kbridge.KLvlErr, "again"))
	a.Poll(t0)
	b, _ = a.assemble(t0.Add(time.Minute))
	if len(b.Logs) != 1 || b.Logs[0].Level != contracts.LevelError {
		t.Errorf("second batch = %+v; want just the new ERROR", b.Logs)
	}
}

// Run stops when its context ends, even while the shipper is backing off against a dead server.
func TestRunStopsWhenContextEnds(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer dead.Close()
	src := &scriptedSource{}
	src.push(kev(1, kbridge.KLvlErr, "e"))
	a := newTestAgent(Config{
		PollEvery: time.Millisecond, FlushEvery: time.Millisecond,
		Shipper: shipper.Config{URL: dead.URL, Client: dead.Client(), BackoffBase: time.Hour, BackoffMax: time.Hour},
	}, src, clock.Real{}, nil)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't return after its context ended")
	}
}
