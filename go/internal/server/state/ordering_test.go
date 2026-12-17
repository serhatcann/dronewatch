package state

import (
	"testing"
	"time"

	"dronewatch/internal/contracts"
)

var t0 = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

func frame(seq uint64, offset time.Duration) contracts.TelemetryFrame {
	return contracts.TelemetryFrame{Seq: seq, TS: t0.Add(offset)}
}

func TestNewer(t *testing.T) {
	last := &Last{BootID: "run-1", Seq: 10, TS: t0}
	cases := []struct {
		name  string
		last  *Last
		boot  string
		frame contracts.TelemetryFrame
		want  bool
	}{
		{"first frame of a drone", nil, "run-1", frame(1, 0), true},
		{"same run, higher seq", last, "run-1", frame(11, time.Second), true},
		{"same run, same seq", last, "run-1", frame(10, time.Second), false},
		{"same run, lower seq", last, "run-1", frame(9, time.Second), false},
		// Within a run seq decides, whatever the device clock says.
		{"same run, higher seq, clock jumped back", last, "run-1", frame(11, -time.Hour), true},
		{"same run, lower seq, clock jumped ahead", last, "run-1", frame(9, time.Hour), false},
		// Across runs seq restarts, so device time decides.
		{"new run, later ts, low seq", last, "run-2", frame(1, time.Second), true},
		{"new run, same ts", last, "run-2", frame(50, 0), false},
		{"new run, earlier ts, high seq", last, "run-2", frame(50, -time.Second), false},
	}
	for _, c := range cases {
		if got := Newer(c.last, c.boot, c.frame); got != c.want {
			t.Errorf("%s: Newer = %v; want %v", c.name, got, c.want)
		}
	}
}

func TestApply(t *testing.T) {
	prev := &Last{BootID: "run-1", Seq: 10, TS: t0}
	cases := []struct {
		name              string
		prev              *Last
		boot              string
		frames            []contracts.TelemetryFrame
		applied, stale    int
		wantBoot          string
		wantSeq           uint64
		wantNewestSeq     uint64 // 0: no frame was applied
		wantLastUnchanged bool
		wantLastOffset    time.Duration
	}{
		{
			name: "in order", prev: prev, boot: "run-1",
			frames:  []contracts.TelemetryFrame{frame(11, time.Second), frame(12, 2*time.Second), frame(13, 3*time.Second)},
			applied: 3, wantBoot: "run-1", wantSeq: 13, wantNewestSeq: 13, wantLastOffset: 3 * time.Second,
		},
		{
			// The shipper sends the newest frame first (D-21); the server sorts.
			name: "newest first", prev: prev, boot: "run-1",
			frames:  []contracts.TelemetryFrame{frame(13, 3*time.Second), frame(12, 2*time.Second), frame(11, time.Second)},
			applied: 3, wantBoot: "run-1", wantSeq: 13, wantNewestSeq: 13, wantLastOffset: 3 * time.Second,
		},
		{
			name: "a backfill older than the state", prev: prev, boot: "run-1",
			frames: []contracts.TelemetryFrame{frame(3, -7*time.Second), frame(2, -8*time.Second)},
			stale:  2, wantBoot: "run-1", wantSeq: 10, wantLastUnchanged: true,
		},
		{
			name: "a batch that straddles the state", prev: prev, boot: "run-1",
			frames:  []contracts.TelemetryFrame{frame(9, -time.Second), frame(11, time.Second)},
			applied: 1, stale: 1, wantBoot: "run-1", wantSeq: 11, wantNewestSeq: 11, wantLastOffset: time.Second,
		},
		{
			name: "clock jumps back mid-run: seq still wins", prev: prev, boot: "run-1",
			frames:  []contracts.TelemetryFrame{frame(11, time.Second), frame(12, -time.Hour)},
			applied: 2, wantBoot: "run-1", wantSeq: 12, wantNewestSeq: 12, wantLastOffset: -time.Hour,
		},
		{
			name: "a new run", prev: prev, boot: "run-2",
			frames:  []contracts.TelemetryFrame{frame(1, time.Minute), frame(2, time.Minute+time.Second)},
			applied: 2, wantBoot: "run-2", wantSeq: 2, wantNewestSeq: 2, wantLastOffset: time.Minute + time.Second,
		},
		{
			name: "an old run's frames arriving late", prev: &Last{BootID: "run-2", Seq: 5, TS: t0.Add(time.Minute)}, boot: "run-1",
			frames: []contracts.TelemetryFrame{frame(99, time.Second)},
			stale:  1, wantBoot: "run-2", wantSeq: 5, wantLastUnchanged: true,
		},
		{
			name: "a drone's first batch", prev: nil, boot: "run-1",
			frames:  []contracts.TelemetryFrame{frame(2, time.Second), frame(1, 0)},
			applied: 2, wantBoot: "run-1", wantSeq: 2, wantNewestSeq: 2, wantLastOffset: time.Second,
		},
		{
			name: "no frames", prev: prev, boot: "run-1",
			wantBoot: "run-1", wantSeq: 10, wantLastUnchanged: true,
		},
	}
	for _, c := range cases {
		res := Apply(c.prev, c.boot, c.frames)
		if res.Applied != c.applied || res.Stale != c.stale {
			t.Errorf("%s: applied %d, stale %d; want %d, %d", c.name, res.Applied, res.Stale, c.applied, c.stale)
		}
		if res.Last == nil || res.Last.BootID != c.wantBoot || res.Last.Seq != c.wantSeq {
			t.Errorf("%s: last = %+v; want run %s seq %d", c.name, res.Last, c.wantBoot, c.wantSeq)
			continue
		}
		if c.wantLastUnchanged && res.Last != c.prev {
			t.Errorf("%s: last changed to %+v", c.name, res.Last)
		}
		if !c.wantLastUnchanged && !res.Last.TS.Equal(t0.Add(c.wantLastOffset)) {
			t.Errorf("%s: last.TS = %v; want %v", c.name, res.Last.TS, t0.Add(c.wantLastOffset))
		}
		switch {
		case c.wantNewestSeq == 0 && res.Newest != nil:
			t.Errorf("%s: newest = %+v; want none", c.name, res.Newest)
		case c.wantNewestSeq != 0 && (res.Newest == nil || res.Newest.Seq != c.wantNewestSeq):
			t.Errorf("%s: newest = %+v; want seq %d", c.name, res.Newest, c.wantNewestSeq)
		}
	}
}

func TestApplyDoesNotModifyItsInput(t *testing.T) {
	frames := []contracts.TelemetryFrame{frame(3, 0), frame(1, 0), frame(2, 0)}
	Apply(nil, "run-1", frames)
	if frames[0].Seq != 3 || frames[1].Seq != 1 || frames[2].Seq != 2 {
		t.Errorf("Apply reordered the caller's slice: %+v", frames)
	}
}
