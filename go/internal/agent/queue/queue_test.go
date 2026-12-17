package queue

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"dronewatch/internal/contracts"
)

func rec(level contracts.Level, seq uint64) contracts.LogRecord {
	return contracts.LogRecord{
		DroneID: "drn-0001", Seq: seq, Source: contracts.SourceKernel, Level: level,
		TS: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC), Message: "event",
	}
}

func drainAll(q *Queue) []contracts.LogRecord { return q.Drain(1 << 30) }

// The burst of the plan: 10k DEBUG and 50 ERROR entries (plus a few INFO) into a small queue.
func TestBurstKeepsErrorsAndShedsDebugFirst(t *testing.T) {
	q := New(Config{HighCap: 100, NormalCap: 100})

	var seq uint64
	offer := func(l contracts.Level) {
		seq++
		q.Offer(rec(l, seq))
	}
	for i := range 10_000 {
		offer(contracts.LevelDebug)
		if i%200 == 0 { // 50 ERRORs spread through the burst
			offer(contracts.LevelError)
		}
		if i%250 == 0 { // 40 INFOs
			offer(contracts.LevelInfo)
		}
	}

	st := q.Stats()
	// DEBUG is admitted only while the normal lane is under half full (50 entries). The INFO
	// records share that lane, so the DEBUG admitted before them is what remains of the 50.
	if st.Dropped[0] < 9_900 {
		t.Errorf("DEBUG dropped = %d; want nearly all of 10000", st.Dropped[0])
	}
	if st.Dropped[1] != 0 || st.Dropped[2] != 0 {
		t.Errorf("INFO/WARN dropped = %d/%d; want 0 (only DEBUG is shed first)", st.Dropped[1], st.Dropped[2])
	}
	if st.Dropped[3] != 0 || st.Dropped[4] != 0 || st.Evicted != 0 {
		t.Fatalf("high-priority loss: dropped ERROR=%d CRITICAL=%d evicted=%d", st.Dropped[3], st.Dropped[4], st.Evicted)
	}

	got := drainAll(q)
	var debug, info, errs int
	for _, r := range got {
		switch r.Level {
		case contracts.LevelDebug:
			debug++
		case contracts.LevelInfo:
			info++
		case contracts.LevelError:
			errs++
		}
	}
	if errs != 50 || info != 40 || uint64(debug)+st.Dropped[0] != 10_000 {
		t.Fatalf("drained ERROR=%d INFO=%d DEBUG=%d (+%d dropped); want 50, 40 and 10000 in all", errs, info, debug, st.Dropped[0])
	}
	// The high lane comes out first, oldest first.
	for i := range 50 {
		if got[i].Level != contracts.LevelError {
			t.Fatalf("record %d is %s; want the 50 ERRORs first", i, got[i].Level)
		}
		if i > 0 && got[i].Seq <= got[i-1].Seq {
			t.Fatalf("high lane out of order at %d", i)
		}
	}
}

func TestDebugAdmittedOnlyBelowHalfFull(t *testing.T) {
	q := New(Config{HighCap: 10, NormalCap: 10})
	for i := range 8 {
		q.Offer(rec(contracts.LevelDebug, uint64(i)))
	}
	if _, normal := q.Len(); normal != 5 {
		t.Fatalf("normal lane holds %d DEBUG; want 5 (half of 10)", normal)
	}
	// INFO and WARN are admitted up to the full lane; then the arrival is dropped.
	for i := range 7 {
		l := contracts.LevelInfo
		if i%2 == 1 {
			l = contracts.LevelWarn
		}
		q.Offer(rec(l, uint64(100+i)))
	}
	st := q.Stats()
	if _, normal := q.Len(); normal != 10 {
		t.Fatalf("normal lane holds %d; want 10", normal)
	}
	if st.Dropped[0] != 3 || st.Dropped[1]+st.Dropped[2] != 2 {
		t.Errorf("dropped = %v; want 3 DEBUG and 2 INFO/WARN", st.Dropped)
	}
	// The records that stayed are the oldest: a full normal lane drops the arrival.
	got := drainAll(q)
	if got[len(got)-1].Seq != 104 {
		t.Errorf("newest kept seq = %d; want 104", got[len(got)-1].Seq)
	}
}

func TestHighLaneOverflowEvictsOldestAndCounts(t *testing.T) {
	q := New(Config{HighCap: 10, NormalCap: 10})
	for i := 1; i <= 25; i++ {
		l := contracts.LevelError
		if i%5 == 0 {
			l = contracts.LevelCritical
		}
		if !q.Offer(rec(l, uint64(i))) {
			t.Fatalf("Offer(%d) refused: the high lane always keeps the newest record", i)
		}
	}
	st := q.Stats()
	if st.Evicted != 15 || st.Dropped[3]+st.Dropped[4] != 15 {
		t.Fatalf("evicted=%d dropped=%v; want 15 evicted", st.Evicted, st.Dropped)
	}
	if st.Dropped[4] != 3 || st.Dropped[3] != 12 { // seq 5, 10 and 15 were CRITICAL
		t.Errorf("per-level drops ERROR=%d CRITICAL=%d; want 12 and 3", st.Dropped[3], st.Dropped[4])
	}
	got := drainAll(q)
	if len(got) != 10 || got[0].Seq != 16 || got[9].Seq != 25 {
		t.Errorf("kept %d records from seq %d to %d; want the newest 10 (16..25)", len(got), got[0].Seq, got[len(got)-1].Seq)
	}
}

func TestDrainTakesAtMostMax(t *testing.T) {
	q := New(Config{HighCap: 8, NormalCap: 64})
	for i := range 20 {
		q.Offer(rec(contracts.LevelInfo, uint64(i)))
	}
	if got := q.Drain(5); len(got) != 5 || got[0].Seq != 0 || got[4].Seq != 4 {
		t.Fatalf("Drain(5) = %d records, first %d", len(got), got[0].Seq)
	}
	if got := q.Drain(100); len(got) != 15 {
		t.Fatalf("Drain(100) = %d records; want the remaining 15", len(got))
	}
	if q.Drain(5) != nil {
		t.Fatal("an empty queue should drain to nil")
	}
}

// Offer allocates nothing once the queue exists.
func TestOfferDoesNotAllocate(t *testing.T) {
	q := New(Config{HighCap: 64, NormalCap: 64})
	r := rec(contracts.LevelInfo, 1)
	e := rec(contracts.LevelError, 2)
	allocs := testing.AllocsPerRun(1000, func() {
		q.Offer(r)
		q.Offer(e)
		q.Drain(8)
	})
	// Drain makes the one slice it returns; Offer makes none.
	if allocs > 1 {
		t.Fatalf("%v allocations per Offer+Offer+Drain; want at most the one result slice", allocs)
	}
}

// Concurrent producers and a consumer, under -race. The high lane is big enough for every ERROR
// and CRITICAL, so none may be lost, and every other record must be either drained or counted.
func TestConcurrentProducersAccountForEveryRecord(t *testing.T) {
	const producers, perProducer = 8, 5_000
	levels := []contracts.Level{
		contracts.LevelDebug, contracts.LevelDebug, contracts.LevelDebug, contracts.LevelInfo,
		contracts.LevelWarn, contracts.LevelError, contracts.LevelCritical,
	}
	q := New(Config{HighCap: producers * perProducer, NormalCap: 256}) // the high lane can't overflow

	var wg sync.WaitGroup
	for p := range producers {
		wg.Go(func() {
			for i := range perProducer {
				q.Offer(rec(levels[(p+i)%len(levels)], uint64(p*perProducer+i)))
			}
		})
	}

	var drained []contracts.LogRecord
	stop := make(chan struct{})
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		for {
			drained = append(drained, q.Drain(100)...)
			select {
			case <-stop:
				return
			default:
				time.Sleep(100 * time.Microsecond)
			}
		}
	}()
	wg.Wait()
	close(stop)
	<-consumerDone
	drained = append(drained, drainAll(q)...)

	st := q.Stats()
	seen := map[uint64]bool{}
	highDrained := 0
	for _, r := range drained {
		if seen[r.Seq] {
			t.Fatalf("record %d came out twice", r.Seq)
		}
		seen[r.Seq] = true
		if r.Level == contracts.LevelError || r.Level == contracts.LevelCritical {
			highDrained++
		}
	}
	// Every record was either drained or counted as dropped.
	if got := uint64(len(drained)) + st.Dropped[0] + st.Dropped[1] + st.Dropped[2]; got != producers*perProducer {
		t.Errorf("drained %d + dropped %v != offered %d", len(drained), st.Dropped, producers*perProducer)
	}
	wantHigh := 0
	for p := range producers {
		for i := range perProducer {
			if l := levels[(p+i)%len(levels)]; l == contracts.LevelError || l == contracts.LevelCritical {
				wantHigh++
			}
		}
	}
	if st.Dropped[3] != 0 || st.Dropped[4] != 0 || highDrained != wantHigh {
		t.Errorf("ERROR/CRITICAL: drained %d of %d, dropped %v", highDrained, wantHigh, st.Dropped)
	}
}

func TestTelemetryBufferDropsOldestAndTakesNewestFirst(t *testing.T) {
	b := NewTelemetryBuffer(5)
	for i := 1; i <= 8; i++ {
		b.Push(contracts.TelemetryFrame{Seq: uint64(i)})
	}
	if b.Len() != 5 || b.Dropped() != 3 {
		t.Fatalf("len=%d dropped=%d; want 5 and 3", b.Len(), b.Dropped())
	}
	got := b.TakeNewest(2)
	if len(got) != 2 || got[0].Seq != 7 || got[1].Seq != 8 {
		t.Fatalf("first take: %v; want seq 7, 8", got)
	}
	got = b.TakeNewest(10)
	if len(got) != 3 || fmt.Sprint(got[0].Seq, got[1].Seq, got[2].Seq) != "4 5 6" {
		t.Fatalf("second take: %v; want seq 4, 5, 6 (the backfill)", got)
	}
	if b.Len() != 0 || b.TakeNewest(10) != nil {
		t.Fatal("buffer should be empty")
	}
}

func TestTelemetryBufferConcurrent(t *testing.T) {
	b := NewTelemetryBuffer(16)
	var wg sync.WaitGroup
	for p := range 4 {
		wg.Go(func() {
			for i := range 2_000 {
				b.Push(contracts.TelemetryFrame{Seq: uint64(p*2_000 + i)})
			}
		})
	}
	wg.Go(func() {
		for range 500 {
			b.TakeNewest(8)
		}
	})
	wg.Wait()
	if b.Len() > 16 {
		t.Fatalf("buffer grew to %d", b.Len())
	}
}
