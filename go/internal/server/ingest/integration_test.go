package ingest_test

// Integration tests: the real handler, store and liveness monitor against a real PostgreSQL
// (see package testdb). They run with the race detector in `make test-go`.

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/server/ingest"
	"dronewatch/internal/server/liveness"
	"dronewatch/internal/server/store"
	"dronewatch/internal/testdb"
)

const (
	bootA = "0193e0a4-0000-7000-8000-00000000000a"
	bootB = "0193e0a4-0000-7000-8000-00000000000b"

	offlineAfter = 15 * time.Second
)

var t0 = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

// recorder is a Publisher that keeps what it is given.
type recorder struct {
	mu     sync.Mutex
	events []contracts.Event
}

func (r *recorder) Publish(events []contracts.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, events...)
}

// take returns the events published since the last call.
func (r *recorder) take() []contracts.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := r.events
	r.events = nil
	return events
}

func count(events []contracts.Event, typ contracts.EventType) (n int) {
	for _, e := range events {
		if e.Type == typ {
			n++
		}
	}
	return n
}

type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	store *store.Store
	clk   *clock.Fake
	pub   *recorder
	h     *ingest.Handler
}

func newEnv(t *testing.T, slots int) *env {
	t.Helper()
	url := testdb.New(t)
	ctx := context.Background()
	st, err := store.Open(ctx, url, 20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	e := &env{t: t, pool: pool, store: st, clk: clock.NewFake(t0), pub: &recorder{}}
	e.h = ingest.NewHandler(st, e.pub, e.clk, quiet(), slots, 10*time.Second)
	return e
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// frame is a telemetry frame stamped offset after t0, carrying the sequence number in its
// altitude so a test can tell which frame the state came from.
func frame(seq uint64, offset time.Duration) contracts.TelemetryFrame {
	return contracts.TelemetryFrame{
		Seq: seq, TS: t0.Add(offset), Lat: 52.37, Lon: 4.89, AltM: float64(seq), BatteryPct: 80,
		SignalDBM: -60, MotorTempC: 40, OpStatus: contracts.OpInFlight, ReportingIntervalMS: 2000,
	}
}

func logLine(drone, boot string, seq uint64, level contracts.Level) contracts.LogRecord {
	return contracts.LogRecord{DroneID: drone, BootID: boot, Seq: seq, TS: t0, Source: contracts.SourceKernel,
		Level: level, Message: fmt.Sprintf("line %d", seq), FirmwareVer: "1.0"}
}

func batch(drone, boot string, frames []contracts.TelemetryFrame, logs ...contracts.LogRecord) *contracts.IngestBatch {
	return &contracts.IngestBatch{BatchID: "b", DroneID: drone, BootID: boot, SentAt: t0, Telemetry: frames, Logs: logs}
}

type reply struct {
	code       int
	retryAfter string
	body       contracts.IngestResponse
}

// post sends a batch through the handler the way an agent does: gzipped JSON.
func (e *env) post(b *contracts.IngestBatch) reply {
	e.t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		e.t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, _ = gz.Write(raw)
	if err := gz.Close(); err != nil {
		e.t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/ingest", &buf)
	req.Header.Set("Content-Encoding", "gzip")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)

	r := reply{code: w.Code, retryAfter: w.Header().Get("Retry-After")}
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &r.body); err != nil {
			e.t.Fatalf("bad response body %q: %v", w.Body, err)
		}
	}
	return r
}

func (e *env) mustPost(b *contracts.IngestBatch) contracts.IngestResponse {
	e.t.Helper()
	r := e.post(b)
	if r.code != http.StatusOK {
		e.t.Fatalf("POST got %d; want 200", r.code)
	}
	return r.body
}

func (e *env) rows(table, drone string) (n int) {
	e.t.Helper()
	err := e.pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table+" WHERE drone_id = $1", drone).Scan(&n)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) drone(id string) contracts.DroneView {
	e.t.Helper()
	all, err := e.store.ListDrones(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	for _, d := range all {
		if d.ID == id {
			return d
		}
	}
	e.t.Fatalf("drone %s not found", id)
	return contracts.DroneView{}
}

// monitor builds a liveness monitor for a server that started at startedAt.
func (e *env) monitor(startedAt time.Time) *liveness.Monitor {
	return &liveness.Monitor{Store: e.store, Pub: e.pub, Clock: e.clk, Log: quiet(),
		StartedAt: startedAt, OfflineAfter: offlineAfter, Interval: time.Second}
}

func (e *env) sweep(m *liveness.Monitor) int {
	e.t.Helper()
	n, err := m.Sweep(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestSameBatchTwiceAddsNothing(t *testing.T) {
	e := newEnv(t, 4)
	b := batch("drn-0001", bootA, []contracts.TelemetryFrame{frame(1, 0), frame(2, time.Second)},
		logLine("drn-0001", bootA, 1, contracts.LevelError), logLine("drn-0001", bootA, 2, contracts.LevelInfo))

	first := e.mustPost(b)
	if first.Telemetry != (contracts.TelemetryCounts{Accepted: 2}) || first.Logs != (contracts.LogCounts{Accepted: 2}) {
		t.Fatalf("first response = %+v", first)
	}
	events := e.pub.take()
	if count(events, contracts.EventLog) != 2 || count(events, contracts.EventDroneState) != 1 {
		t.Errorf("first batch published %d logs and %d drone_state; want 2 and 1",
			count(events, contracts.EventLog), count(events, contracts.EventDroneState))
	}
	before := e.drone("drn-0001")

	// The agent's response was lost, so it sends the same batch again.
	second := e.mustPost(b)
	if second.Telemetry != (contracts.TelemetryCounts{Duplicate: 2}) || second.Logs != (contracts.LogCounts{Duplicate: 2}) {
		t.Errorf("second response = %+v; want everything duplicate", second)
	}
	if e.rows("telemetry", "drn-0001") != 2 || e.rows("logs", "drn-0001") != 2 {
		t.Errorf("rows after the retry: %d telemetry, %d logs; want 2 and 2", e.rows("telemetry", "drn-0001"), e.rows("logs", "drn-0001"))
	}
	if events := e.pub.take(); len(events) != 0 {
		t.Errorf("a duplicate batch published %d events; want none", len(events))
	}
	after := e.drone("drn-0001")
	if after.Version != before.Version || *after.AltM != *before.AltM {
		t.Errorf("a duplicate batch changed the state: version %d → %d", before.Version, after.Version)
	}
}

func TestFramesDeliveredNewestFirst(t *testing.T) {
	e := newEnv(t, 4)
	// The shipper sends the newest frame first (D-21).
	r := e.mustPost(batch("drn-0001", bootA, []contracts.TelemetryFrame{
		frame(5, 5*time.Second), frame(4, 4*time.Second), frame(3, 3*time.Second), frame(2, 2*time.Second), frame(1, time.Second),
	}))
	if r.Telemetry.Accepted != 5 || r.Telemetry.Stale != 0 {
		t.Errorf("response = %+v; want 5 accepted", r.Telemetry)
	}
	d := e.drone("drn-0001")
	if *d.AltM != 5 || !d.LastTS.Equal(t0.Add(5*time.Second)) {
		t.Errorf("state follows frame %v at %v; want frame 5", *d.AltM, d.LastTS)
	}
	// One batch is one transition: the drone came online (version 1), with no further steps.
	if d.Version != 1 || d.Connectivity != contracts.Online {
		t.Errorf("version %d, %s; want version 1, ONLINE", d.Version, d.Connectivity)
	}
	if events := e.pub.take(); count(events, contracts.EventDroneState) != 1 {
		t.Errorf("published %d drone_state events; want 1", count(events, contracts.EventDroneState))
	}
}

func TestOlderFramesAreStoredButChangeNothing(t *testing.T) {
	e := newEnv(t, 4)
	e.mustPost(batch("drn-0001", bootA, []contracts.TelemetryFrame{frame(10, 10*time.Second)}))
	before := e.drone("drn-0001")
	e.pub.take()

	// After an outage the agent backfills the frames it still holds.
	r := e.mustPost(batch("drn-0001", bootA, []contracts.TelemetryFrame{frame(9, 9*time.Second), frame(8, 8*time.Second)}))
	if r.Telemetry != (contracts.TelemetryCounts{Stale: 2}) {
		t.Errorf("response = %+v; want 2 stale", r.Telemetry)
	}
	if e.rows("telemetry", "drn-0001") != 3 {
		t.Errorf("%d telemetry rows; want 3: stale frames are kept as history", e.rows("telemetry", "drn-0001"))
	}
	after := e.drone("drn-0001")
	if *after.AltM != 10 || after.Version != before.Version {
		t.Errorf("a stale batch moved the state: altitude %v, version %d → %d", *after.AltM, before.Version, after.Version)
	}
	if events := e.pub.take(); len(events) != 0 {
		t.Errorf("a stale batch published %d events; want none", len(events))
	}
}

func TestDeviceClockJumpingBackwardsKeepsFollowingSeq(t *testing.T) {
	e := newEnv(t, 4)
	e.mustPost(batch("drn-0001", bootA, []contracts.TelemetryFrame{frame(1, time.Minute), frame(2, time.Minute+time.Second)}))

	// The clock steps back an hour (an NTP correction): later frames carry earlier timestamps.
	r := e.mustPost(batch("drn-0001", bootA, []contracts.TelemetryFrame{frame(3, -time.Hour), frame(4, -time.Hour+time.Second)}))
	if r.Telemetry.Accepted != 2 || r.Telemetry.Stale != 0 {
		t.Errorf("response = %+v; want 2 accepted", r.Telemetry)
	}
	if d := e.drone("drn-0001"); *d.AltM != 4 {
		t.Errorf("state follows frame %v; want frame 4, the highest seq", *d.AltM)
	}
}

func TestAgentRestartStartsANewRun(t *testing.T) {
	e := newEnv(t, 4)
	e.mustPost(batch("drn-0001", bootA, []contracts.TelemetryFrame{frame(500, 0), frame(501, time.Second)},
		logLine("drn-0001", bootA, 1, contracts.LevelError)))

	// The agent restarts: a new boot_id, with seq back at 1 and a later device time. Its frames
	// and logs must not collide with the old run's keys.
	r := e.mustPost(batch("drn-0001", bootB, []contracts.TelemetryFrame{frame(1, time.Minute), frame(2, time.Minute+time.Second)},
		logLine("drn-0001", bootB, 1, contracts.LevelError)))
	if r.Telemetry.Accepted != 2 || r.Logs.Accepted != 1 {
		t.Errorf("response = %+v; want 2 frames and 1 log accepted", r)
	}
	if d := e.drone("drn-0001"); *d.AltM != 2 {
		t.Errorf("state follows frame %v; want frame 2 of the new run", *d.AltM)
	}

	// A frame of the old run that was still in flight arrives late: it is older by device time.
	late := e.mustPost(batch("drn-0001", bootA, []contracts.TelemetryFrame{frame(502, 2*time.Second)}))
	if late.Telemetry != (contracts.TelemetryCounts{Stale: 1}) {
		t.Errorf("late frame of the old run: %+v; want stale", late.Telemetry)
	}
	if d := e.drone("drn-0001"); *d.AltM != 2 {
		t.Errorf("the old run's late frame moved the state to %v", *d.AltM)
	}
	if e.rows("telemetry", "drn-0001") != 5 || e.rows("logs", "drn-0001") != 2 {
		t.Errorf("%d telemetry and %d log rows; want 5 and 2", e.rows("telemetry", "drn-0001"), e.rows("logs", "drn-0001"))
	}
}

func TestConcurrentBatchesForOneDrone(t *testing.T) {
	e := newEnv(t, 16)
	const batches, perBatch = 8, 10

	// Eight batches of ten frames, each sent twice at the same moment, in no particular order.
	var wg sync.WaitGroup
	replies := make(chan reply, 2*batches)
	for i := range batches {
		var frames []contracts.TelemetryFrame
		var logs []contracts.LogRecord
		for j := range perBatch {
			seq := uint64(i*perBatch + j + 1)
			frames = append(frames, frame(seq, time.Duration(seq)*time.Second))
			logs = append(logs, logLine("drn-0001", bootA, seq, contracts.LevelInfo))
		}
		b := batch("drn-0001", bootA, frames, logs...)
		for range 2 {
			wg.Add(1)
			go func() { defer wg.Done(); replies <- e.post(b) }()
		}
	}
	wg.Wait()
	close(replies)

	var tel contracts.TelemetryCounts
	var lg contracts.LogCounts
	for r := range replies {
		if r.code != http.StatusOK {
			t.Fatalf("got %d; want 200", r.code)
		}
		tel.Accepted += r.body.Telemetry.Accepted
		tel.Stale += r.body.Telemetry.Stale
		tel.Duplicate += r.body.Telemetry.Duplicate
		lg.Accepted += r.body.Logs.Accepted
		lg.Duplicate += r.body.Logs.Duplicate
	}
	total := batches * perBatch
	// The row lock makes the batches apply one at a time, so each key is inserted exactly once:
	// the first copy of a batch sees it as new, the second as duplicate.
	if tel.Accepted+tel.Stale != total || tel.Duplicate != total || lg.Accepted != total || lg.Duplicate != total {
		t.Errorf("telemetry %+v, logs %+v; want %d new and %d duplicate of each", tel, lg, total, total)
	}
	if e.rows("telemetry", "drn-0001") != total || e.rows("logs", "drn-0001") != total {
		t.Errorf("%d telemetry and %d log rows; want %d of each", e.rows("telemetry", "drn-0001"), e.rows("logs", "drn-0001"), total)
	}
	if d := e.drone("drn-0001"); *d.AltM != float64(total) {
		t.Errorf("state follows frame %v; want frame %d, the highest seq", *d.AltM, total)
	}
}

func TestDroneGoesOfflineAfterItsWindowAndComesBack(t *testing.T) {
	e := newEnv(t, 4)
	m := e.monitor(t0)
	slow := frame(1, 0)
	slow.ReportingIntervalMS = 10_000                                         // 3 × 10 s = 30 s, longer than the 15 s floor
	e.mustPost(batch("fast", bootA, []contracts.TelemetryFrame{frame(1, 0)})) // 3 × 2 s: the 15 s floor applies
	e.mustPost(batch("slow", bootA, []contracts.TelemetryFrame{slow}))
	e.pub.take()

	e.clk.Advance(15 * time.Second)
	if n := e.sweep(m); n != 0 {
		t.Fatalf("%d drones offline after exactly 15 s; the window is 'more than' 15 s", n)
	}
	e.clk.Advance(time.Second) // 16 s
	if n := e.sweep(m); n != 1 || e.drone("fast").Connectivity != contracts.Offline || e.drone("slow").Connectivity != contracts.Online {
		t.Fatalf("after 16 s: want only fast offline")
	}
	events := e.pub.take()
	if count(events, contracts.EventDroneState) != 1 || events[0].Data.(contracts.DroneView).DisplayStatus != contracts.StatusOffline {
		t.Errorf("the sweep published %+v; want one OFFLINE drone_state", events)
	}
	e.clk.Advance(15 * time.Second) // 31 s: slow's own window of 30 s has run out
	if n := e.sweep(m); n != 1 || e.drone("slow").Connectivity != contracts.Offline {
		t.Fatalf("after 31 s: want slow offline too")
	}
	if n := e.sweep(m); n != 0 {
		t.Errorf("a second sweep marked %d drones; offline drones are left alone", n)
	}

	// The next accepted ingest brings the drone back. Even a batch of duplicates counts: the
	// drone is clearly alive.
	offline := e.drone("fast")
	e.pub.take()
	e.mustPost(batch("fast", bootA, []contracts.TelemetryFrame{frame(1, 0)}))
	back := e.drone("fast")
	if back.Connectivity != contracts.Online || back.Version != offline.Version+1 || !back.LastSeenAt.Equal(e.clk.Now()) {
		t.Errorf("after the retry: %s, version %d → %d, last seen %v", back.Connectivity, offline.Version, back.Version, back.LastSeenAt)
	}
	if events := e.pub.take(); count(events, contracts.EventDroneState) != 1 {
		t.Errorf("the reconnect published %d drone_state events; want 1", count(events, contracts.EventDroneState))
	}
}

func TestNoDroneGoesOfflineBeforeAFullWindowAfterAServerRestart(t *testing.T) {
	e := newEnv(t, 4)
	e.mustPost(batch("drn-0001", bootA, []contracts.TelemetryFrame{frame(1, 0)}))
	e.mustPost(batch("drn-0002", bootA, []contracts.TelemetryFrame{frame(1, 0)}))

	// The server is down for ten minutes: both drones' last_seen_at is now very old.
	e.clk.Advance(10 * time.Minute)
	restarted := e.monitor(e.clk.Now())

	if n := e.sweep(restarted); n != 0 {
		t.Fatalf("%d drones went offline in the first sweep after the restart", n)
	}
	e.clk.Advance(offlineAfter) // a full window has passed, but not more than a full window
	if n := e.sweep(restarted); n != 0 {
		t.Fatalf("%d drones went offline before they had a full window to report", n)
	}

	// drn-0001 reports within the window; drn-0002 stays silent.
	e.clk.Advance(-5 * time.Second)
	e.mustPost(batch("drn-0001", bootA, []contracts.TelemetryFrame{frame(2, 0)}))
	e.clk.Advance(6 * time.Second)
	if n := e.sweep(restarted); n != 1 || e.drone("drn-0002").Connectivity != contracts.Offline || e.drone("drn-0001").Connectivity != contracts.Online {
		t.Errorf("want only the silent drn-0002 offline once its window has run out")
	}
}

func TestOverloadAnswers503AndNothingIsLostOnceRetriesFinish(t *testing.T) {
	const drones = 60
	e := newEnv(t, 2) // two transactions at a time, sixty agents

	var wg sync.WaitGroup
	var mu sync.Mutex
	shed := 0
	for i := range drones {
		id := fmt.Sprintf("drn-%04d", i+1)
		b := batch(id, bootA, []contracts.TelemetryFrame{frame(1, 0), frame(2, time.Second)},
			logLine(id, bootA, 1, contracts.LevelCritical), logLine(id, bootA, 2, contracts.LevelDebug))
		wg.Add(1)
		go func() {
			defer wg.Done()
			// An agent: on 503, wait and resend the same batch.
			for attempt := 0; attempt < 500; attempt++ {
				r := e.post(b)
				if r.code == http.StatusOK {
					return
				}
				if r.code != http.StatusServiceUnavailable || r.retryAfter == "" {
					t.Errorf("%s: got %d (Retry-After %q); want 200 or 503 with Retry-After", id, r.code, r.retryAfter)
					return
				}
				mu.Lock()
				shed++
				mu.Unlock()
				time.Sleep(time.Millisecond)
			}
			t.Errorf("%s: still shed after 500 attempts", id)
		}()
	}
	wg.Wait()

	if got := e.h.Shed(); int(got) != shed {
		t.Errorf("Shed() = %d but the agents saw %d 503s", got, shed)
	}
	var telRows, logRows, droneRows int
	ctx := context.Background()
	for query, dst := range map[string]*int{
		"SELECT count(*) FROM telemetry": &telRows, "SELECT count(*) FROM logs": &logRows, "SELECT count(*) FROM drones": &droneRows,
	} {
		if err := e.pool.QueryRow(ctx, query).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	if telRows != 2*drones || logRows != 2*drones || droneRows != drones {
		t.Errorf("%d telemetry, %d log rows, %d drones; want %d, %d and %d, each exactly once", telRows, logRows, droneRows, 2*drones, 2*drones, drones)
	}
	t.Logf("%d of the first attempts were shed with 503", shed)
}
