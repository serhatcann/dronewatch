package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"dronewatch/internal/agent/kbridge"
	"dronewatch/internal/agent/shipper"
	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/server/ingest"
)

// fakeIngest is the server of the plan's done-when, reduced to what the agent can observe: an
// idempotent store keyed by (drone_id, boot_id, seq), and a switch that takes it down.
type fakeIngest struct {
	*httptest.Server

	mu        sync.Mutex
	down      bool                           // answer 503 without storing anything
	logs      map[string]contracts.LogRecord // key → record: the "database"
	duplicate int                            // log records that arrived again after being stored
}

func newFakeIngest(t *testing.T) *fakeIngest {
	t.Helper()
	f := &fakeIngest{logs: map[string]contracts.LogRecord{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeIngest) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func (f *fakeIngest) handle(w http.ResponseWriter, r *http.Request) {
	b, rerr := ingest.Decode(w, r, time.Now()) // the server's real decoder and validator
	if rerr != nil {
		http.Error(w, rerr.Msg, rerr.Status)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	for _, l := range b.Logs {
		k := fmt.Sprintf("%s/%s/%d", l.DroneID, l.BootID, l.Seq)
		if _, dup := f.logs[k]; dup {
			f.duplicate++
		}
		f.logs[k] = l
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{}`))
}

// kernelSeqs lists the kernel_seq of every stored kernel record at or above ERROR.
func (f *fakeIngest) highKernelSeqs() map[uint32]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[uint32]int{}
	for _, l := range f.logs {
		if l.Source == contracts.SourceKernel && (l.Level == contracts.LevelError || l.Level == contracts.LevelCritical) {
			out[*l.KernelSeq]++
		}
	}
	return out
}

// scenario feeds an agent 100 chunks of 20 kernel events (one ERROR or CRITICAL and 19 DEBUG or
// INFO each), so 100 high-priority events and 1,900 low ones in all.
func scenario() (src *scriptedSource, wantHigh map[uint32]bool) {
	src, wantHigh = &scriptedSource{}, map[uint32]bool{}
	seq := uint32(0)
	for c := range 100 {
		var chunk []kbridge.KEvent
		for i := range 20 {
			seq++
			lvl := kbridge.KLvlDebug
			switch {
			case i == 0 && c%10 == 0:
				lvl = kbridge.KLvlCrit
			case i == 0:
				lvl = kbridge.KLvlErr
			case i%4 == 0:
				lvl = kbridge.KLvlInfo
			}
			if i == 0 {
				wantHigh[seq] = true
			}
			chunk = append(chunk, kev(seq, lvl, "event"))
		}
		src.push(chunk...)
	}
	return src, wantHigh
}

func fastAgent(srv *fakeIngest, src kbridge.Source) *Agent {
	return newTestAgent(Config{
		PollEvery: 2 * time.Millisecond, FlushEvery: 5 * time.Millisecond, ReportInterval: 10 * time.Millisecond,
		Shipper: shipper.Config{
			URL: srv.URL, Client: srv.Client(), AttemptTimeout: 50 * time.Millisecond,
			BackoffBase: time.Millisecond, BackoffMax: 10 * time.Millisecond,
		},
	}, src, clock.Real{}, nil)
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The done-when of Phase 2, in miniature: the server is down while the drone keeps producing
// (including DEBUG noise that overflows the normal lane); after it comes back, every ERROR and
// CRITICAL is stored exactly once, and DEBUG is the only thing that was shed.
func TestOutageLosesNoErrorOrCritical(t *testing.T) {
	srv := newFakeIngest(t)
	srv.setDown(true)
	src, wantHigh := scenario()
	a := fastAgent(srv, src)

	go a.Run(t.Context())

	// The whole scenario is produced during the outage, and the shipper keeps failing meanwhile.
	eventually(t, "the scenario to be produced", func() bool { return src.pending() == 0 })
	eventually(t, "retries during the outage", func() bool { return a.Stats().Shipper.Retries >= 5 })
	if got := len(srv.highKernelSeqs()); got != 0 {
		t.Fatalf("%d records stored during the outage", got)
	}
	st := a.Stats()
	if st.Queue.Dropped[0] == 0 {
		t.Fatalf("the normal lane never overflowed (dropped %v): the test isn't exercising shedding", st.Queue.Dropped)
	}

	srv.setDown(false)

	eventually(t, "every ERROR/CRITICAL to arrive", func() bool { return len(srv.highKernelSeqs()) == len(wantHigh) })
	got := srv.highKernelSeqs()
	for seq := range wantHigh {
		if got[seq] != 1 {
			t.Errorf("kernel event %d stored %d times; want exactly once", seq, got[seq])
		}
	}
	st = a.Stats()
	if st.Queue.Dropped[3] != 0 || st.Queue.Dropped[4] != 0 {
		t.Errorf("the agent counted high-priority drops: %v", st.Queue.Dropped)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.duplicate != 0 {
		t.Errorf("%d records arrived twice although no response was lost", srv.duplicate)
	}
}
