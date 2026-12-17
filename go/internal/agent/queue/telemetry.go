package queue

import (
	"sync"

	"dronewatch/internal/contracts"
)

// TelemetryBuffer is a bounded ring of telemetry frames. When it is full the oldest frame is
// dropped, because after an outage the newest frames matter most. The shipper takes frames
// newest first, so the server's state recovers at once and older frames backfill history.
type TelemetryBuffer struct {
	mu      sync.Mutex
	frames  ring[contracts.TelemetryFrame]
	dropped uint64
}

func NewTelemetryBuffer(capacity int) *TelemetryBuffer {
	return &TelemetryBuffer{frames: newRing[contracts.TelemetryFrame](max(capacity, 1))}
}

// Push adds a frame without blocking. A full buffer drops its oldest frame first.
func (b *TelemetryBuffer) Push(f contracts.TelemetryFrame) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.frames.full() {
		b.frames.popFront()
		b.dropped++
	}
	b.frames.push(f)
}

// TakeNewest removes up to max of the newest frames and returns them in ascending seq order.
func (b *TelemetryBuffer) TakeNewest(max int) []contracts.TelemetryFrame {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := min(max, b.frames.len())
	if n <= 0 {
		return nil
	}
	out := make([]contracts.TelemetryFrame, n)
	for i := n - 1; i >= 0; i-- { // fill from the back, so the result is oldest first
		out[i], _ = b.frames.popBack()
	}
	return out
}

// Peek returns the seq of the newest frame and how many frames are held; 0, 0 when empty.
func (b *TelemetryBuffer) Peek() (newestSeq uint64, n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.frames.back()
	if !ok {
		return 0, 0
	}
	return f.Seq, b.frames.len()
}

func (b *TelemetryBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.frames.len()
}

// Dropped counts the frames pushed out by newer ones.
func (b *TelemetryBuffer) Dropped() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}
