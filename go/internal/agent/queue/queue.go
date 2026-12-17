// Package queue holds the agent's two bounded buffers, the backpressure core of the edge:
// the log Queue (two priority lanes) and the TelemetryBuffer. Both are preallocated rings
// behind one mutex. Producers (the kernel poller and the agent's own slog handler) never block,
// and every record that is shed is counted.
//
// Why a mutex and not a lock-free structure: each drone has two or three producers and one
// consumer, and a critical section is a copy into a slice slot, so the lock is almost never
// contended. A lock-free ring would add memory-ordering risk for no measurable gain (D-20).
package queue

import (
	"sync"

	"dronewatch/internal/contracts"
)

// Config sizes the two lanes. HighCap holds ERROR and CRITICAL; NormalCap holds DEBUG, INFO and
// WARN. The high lane is the larger one, because it is the one that must survive an outage.
type Config struct {
	HighCap   int
	NormalCap int
}

// minCap keeps both lanes usable: the DEBUG limit is half the normal lane.
const minCap = 2

// numLevels is the number of log levels (DEBUG … CRITICAL).
const numLevels = 5

// Queue is the agent's log queue. Create one with New.
type Queue struct {
	mu         sync.Mutex
	high       ring[contracts.LogRecord]
	normal     ring[contracts.LogRecord]
	debugLimit int // DEBUG is admitted only while the normal lane holds fewer than this

	dropped [numLevels]uint64
	evicted uint64 // high-lane records pushed out by newer ones
}

func New(cfg Config) *Queue {
	cfg.HighCap = max(cfg.HighCap, minCap)
	cfg.NormalCap = max(cfg.NormalCap, minCap)
	return &Queue{
		high:       newRing[contracts.LogRecord](cfg.HighCap),
		normal:     newRing[contracts.LogRecord](cfg.NormalCap),
		debugLimit: cfg.NormalCap / 2,
	}
}

// Offer adds a record without blocking and reports whether the record was kept.
//
//   - ERROR and CRITICAL go to the high lane. If it is full, the oldest record is pushed out
//     to make room (counted as dropped at its own level, and as evicted): the one documented
//     last resort. The new record is always kept.
//   - DEBUG is admitted to the normal lane only while that lane is under half full.
//   - INFO and WARN are admitted until the normal lane is full; then the new record is dropped.
//
// Every drop is counted per level.
func (q *Queue) Offer(r contracts.LogRecord) bool {
	lvl := levelIndex(r.Level)
	q.mu.Lock()
	defer q.mu.Unlock()

	if lvl >= levelIndex(contracts.LevelError) {
		if q.high.full() {
			old, _ := q.high.popFront()
			q.dropped[levelIndex(old.Level)]++
			q.evicted++
		}
		q.high.push(r)
		return true
	}
	if q.normal.full() || (lvl == 0 && q.normal.len() >= q.debugLimit) {
		q.dropped[lvl]++
		return false
	}
	q.normal.push(r)
	return true
}

// Drain removes up to max records, oldest first, taking the whole high lane before the normal
// lane. It returns nil when the queue is empty.
func (q *Queue) Drain(max int) []contracts.LogRecord {
	q.mu.Lock()
	defer q.mu.Unlock()

	n := min(max, q.high.len()+q.normal.len())
	if n <= 0 {
		return nil
	}
	out := make([]contracts.LogRecord, 0, n)
	for len(out) < n {
		lane := &q.high
		if lane.len() == 0 {
			lane = &q.normal
		}
		r, _ := lane.popFront()
		out = append(out, r)
	}
	return out
}

// Len returns how many records wait in each lane.
func (q *Queue) Len() (high, normal int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.high.len(), q.normal.len()
}

// Stats is a copy of the queue's counters. Dropped is indexed by level: DEBUG, INFO, WARN, ERROR,
// CRITICAL.
type Stats struct {
	Dropped [numLevels]uint64
	Evicted uint64 // high-lane records pushed out by newer ones; also counted in Dropped
}

func (q *Queue) Stats() Stats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return Stats{Dropped: q.dropped, Evicted: q.evicted}
}

// levelIndex maps a level to 0 (DEBUG) … 4 (CRITICAL). An unknown level counts as INFO.
func levelIndex(l contracts.Level) int {
	if i, ok := l.Rank(); ok {
		return int(i)
	}
	return 1
}
