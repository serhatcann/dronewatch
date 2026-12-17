package agent

import (
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand/v2"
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

// How the fake server treats a request.
type fault int

const (
	faultNone     fault = iota // process the batch and answer 200
	fault503                   // answer 503 + Retry-After without processing
	faultHang                  // never answer; the agent's attempt timeout fires
	faultLoseResp              // process the batch, then close the connection without answering
)

// fakeIngest is the server of the plan's done-when, reduced to what the agent can observe: an
// idempotent store keyed by (drone_id, boot_id, seq), and a way to break the connection.
type fakeIngest struct {
	*httptest.Server
	pick func() fault // chooses a fault per request

	mu        sync.Mutex
	logs      map[string]contracts.LogRecord   // key → record: the "database"
	frames    map[string]bool                  // telemetry keys
	bodies    map[string]map[[32]byte]struct{} // batch_id → distinct request bodies seen
	requests  int
	lost      int // responses thrown away after processing
	duplicate int // log records that arrived again after being stored
}

func newFakeIngest(t *testing.T, pick func() fault) *fakeIngest {
	t.Helper()
	f := &fakeIngest{
		pick: pick, logs: map[string]contracts.LogRecord{}, frames: map[string]bool{},
		bodies: map[string]map[[32]byte]struct{}{},
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeIngest) handle(w http.ResponseWriter, r *http.Request) {
	fl := f.pick()
	if fl == fault503 || fl == faultHang {
		// Read the body first: only then does net/http watch the connection, so only then is
		// r.Context() cancelled when the client gives up.
		_, _ = io.Copy(io.Discard, r.Body)
	}
	switch fl {
	case fault503:
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
		f.count(func() {})
		return
	case faultHang:
		f.count(func() {})
		<-r.Context().Done()
		return
	}

	var raw teeBuffer
	r.Body = io.NopCloser(io.TeeReader(r.Body, &raw))
	b, rerr := ingest.Decode(w, r, time.Now()) // the server's real decoder and validator
	if rerr != nil {
		http.Error(w, rerr.Msg, rerr.Status)
		return
	}
	f.count(func() {
		sum := sha256.Sum256(raw.b)
		if f.bodies[b.BatchID] == nil {
			f.bodies[b.BatchID] = map[[32]byte]struct{}{}
		}
		f.bodies[b.BatchID][sum] = struct{}{}
		for _, l := range b.Logs {
			k := fmt.Sprintf("%s/%s/%d", l.DroneID, l.BootID, l.Seq)
			if _, dup := f.logs[k]; dup {
				f.duplicate++
			}
			f.logs[k] = l
		}
		for _, fr := range b.Telemetry {
			f.frames[fmt.Sprintf("%s/%s/%d", b.DroneID, b.BootID, fr.Seq)] = true
		}
		if fl == faultLoseResp {
			f.lost++
		}
	})
	if fl == faultLoseResp {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{}`))
}

func (f *fakeIngest) count(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	fn()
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

type teeBuffer struct{ b []byte }

func (t *teeBuffer) Write(p []byte) (int, error) { t.b = append(t.b, p...); return len(p), nil }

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
	var down sync.Mutex
	isDown := true
	srv := newFakeIngest(t, func() fault {
		down.Lock()
		defer down.Unlock()
		if isDown {
			return fault503
		}
		return faultNone
	})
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

	down.Lock()
	isDown = false
	down.Unlock()

	eventually(t, "every ERROR/CRITICAL to arrive", func() bool { return len(srv.highKernelSeqs()) == len(wantHigh) })
	got := srv.highKernelSeqs()
	for seq := range wantHigh {
		if got[seq] != 1 {
			t.Errorf("kernel event %d stored %d times; want exactly once", seq, got[seq])
		}
	}
	st = a.Stats()
	if st.Queue.Dropped[3] != 0 || st.Queue.Dropped[4] != 0 || st.Queue.Evicted != 0 {
		t.Errorf("the agent counted high-priority drops: %v", st.Queue.Dropped)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.duplicate != 0 {
		t.Errorf("%d records arrived twice although no response was lost", srv.duplicate)
	}
}

// Timeouts, 503s and lost responses at random, for a while: every ERROR and CRITICAL still
// arrives exactly once, and every retry carried the very same bytes.
func TestFlakyServerLosesNothingAndRetriesAreIdentical(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 7))
	var rmu sync.Mutex
	var flaky = true
	srv := newFakeIngest(t, func() fault {
		rmu.Lock()
		defer rmu.Unlock()
		if !flaky {
			return faultNone
		}
		switch r := rng.IntN(100); {
		case r < 30:
			return fault503
		case r < 40:
			return faultHang
		case r < 70:
			return faultLoseResp
		default:
			return faultNone
		}
	})
	src, wantHigh := scenario()
	a := fastAgent(srv, src)
	go a.Run(t.Context())

	eventually(t, "the scenario to be produced", func() bool { return src.pending() == 0 })
	eventually(t, "some retries", func() bool { return a.Stats().Shipper.Retries >= 10 })
	rmu.Lock()
	flaky = false // the network heals
	rmu.Unlock()

	eventually(t, "every ERROR/CRITICAL to arrive", func() bool { return len(srv.highKernelSeqs()) == len(wantHigh) })
	for seq, n := range srv.highKernelSeqs() {
		if n != 1 {
			t.Errorf("kernel event %d stored %d times", seq, n)
		}
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for id, set := range srv.bodies {
		if len(set) != 1 {
			t.Errorf("batch %s was sent with %d different bodies; a retry must resend identical bytes", id, len(set))
		}
	}
	if srv.lost > 0 && srv.duplicate == 0 {
		t.Errorf("%d responses were lost but the server saw no repeated record: retries aren't resending", srv.lost)
	}
	t.Logf("%d requests for %d batches; %d responses lost; %d records re-sent and deduplicated",
		srv.requests, len(srv.bodies), srv.lost, srv.duplicate)
}
