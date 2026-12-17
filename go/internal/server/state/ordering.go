package state

import (
	"cmp"
	"slices"
	"time"

	"dronewatch/internal/contracts"
)

// Last identifies the newest telemetry frame applied to a drone's state: the agent run it came
// from, its sequence number within that run, and its device time. They are the drone_state
// columns last_boot_id, last_seq and last_ts (§3.5).
type Last struct {
	BootID string
	Seq    uint64
	TS     time.Time
}

// Newer reports whether frame f of run bootID is newer than the state described by last (§3.6,
// Ordering). Within one run the sequence number is authoritative, so a device clock that jumps
// backwards can't freeze the state. Sequence numbers restart with every run, so across runs
// device time is the only order there is. A drone with no applied frame accepts its first.
func Newer(last *Last, bootID string, f contracts.TelemetryFrame) bool {
	switch {
	case last == nil:
		return true
	case last.BootID == bootID:
		return f.Seq > last.Seq
	default:
		return f.TS.After(last.TS)
	}
}

// Result is what applying a batch of new frames to a drone's state produced.
type Result struct {
	Last    *Last                      // the state's newest frame afterwards; nil if the drone has never sent one
	Applied []contracts.TelemetryFrame // frames that were newer than the state when their turn came, in seq order
	Stale   int                        // frames that weren't: stored as history, but they change nothing
}

// Newest is the newest frame this batch applied, or nil if it applied none.
func (r Result) Newest() *contracts.TelemetryFrame {
	if len(r.Applied) == 0 {
		return nil
	}
	return &r.Applied[len(r.Applied)-1]
}

// Apply feeds the frames of one batch (one boot_id, none of them a duplicate) to the state
// whose newest frame is prev. It sorts them by sequence number and applies each in turn, so the
// order they arrived in doesn't matter: the newest frame of a batch always ends up as the
// state, and the older ones in the same batch are applied on the way, each one newer than the
// last. Frames older than prev are stale. Only applied frames may drive alert transitions.
// Apply is pure: it reads no clock and does no I/O.
func Apply(prev *Last, bootID string, frames []contracts.TelemetryFrame) Result {
	res := Result{Last: prev}
	sorted := slices.SortedFunc(slices.Values(frames), func(a, b contracts.TelemetryFrame) int {
		return cmp.Compare(a.Seq, b.Seq)
	})
	for _, f := range sorted {
		if !Newer(res.Last, bootID, f) {
			res.Stale++
			continue
		}
		res.Applied = append(res.Applied, f)
		res.Last = &Last{BootID: bootID, Seq: f.Seq, TS: f.TS}
	}
	return res
}
