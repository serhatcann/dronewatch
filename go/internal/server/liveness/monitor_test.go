package liveness

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
)

// fakeStore applies the liveness rule to one drone, as the store's UPDATE does, or fails while down.
type fakeStore struct {
	lastSeen time.Time
	offline  bool
	down     bool
}

func (f *fakeStore) MarkOffline(_ context.Context, now, watchingSince time.Time, offlineAfter time.Duration) ([]contracts.DroneView, error) {
	if f.down {
		return nil, errors.New("database unreachable")
	}
	if f.offline || now.Sub(later(f.lastSeen, watchingSince)) <= offlineAfter {
		return nil, nil
	}
	f.offline = true
	return []contracts.DroneView{{ID: "drn-0001"}}, nil
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

type countingPub struct{ events int }

func (p *countingPub) Publish(events []contracts.Event) { p.events += len(events) }

var t0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func newMonitor(store *fakeStore, clk *clock.Fake) (*Monitor, *countingPub) {
	pub := &countingPub{}
	return &Monitor{
		Store: store, Pub: pub, Clock: clk, Log: slog.New(slog.DiscardHandler),
		StartedAt: t0, OfflineAfter: 15 * time.Second, Interval: time.Second,
	}, pub
}

// sweepAt moves the clock to t0+at and sweeps, failing the test on an unexpected result.
func sweepAt(t *testing.T, m *Monitor, clk *clock.Fake, at time.Duration, wantMarked int, wantErr bool) {
	t.Helper()
	clk.Advance(t0.Add(at).Sub(clk.Now()))
	n, err := m.Sweep(context.Background())
	if (err != nil) != wantErr || n != wantMarked {
		t.Fatalf("sweep at +%v = (%d, %v), want %d marked, error %v", at, n, err, wantMarked, wantErr)
	}
}

func TestSilentDroneGoesOfflineAfterTheWindowFromServerStart(t *testing.T) {
	store := &fakeStore{lastSeen: t0.Add(-time.Hour)} // last seen long before this server started
	clk := clock.NewFake(t0)
	m, pub := newMonitor(store, clk)

	sweepAt(t, m, clk, 15*time.Second, 0, false) // within the startup grace
	sweepAt(t, m, clk, 16*time.Second, 1, false)
	if pub.events != 1 {
		t.Errorf("published %d events, want the drone's new state", pub.events)
	}
}

// After the database comes back, the grace restarts: the drones couldn't be heard while it was
// down, so the first working sweep must not mark them OFFLINE.
func TestNoDroneGoesOfflineRightAfterTheDatabaseReturns(t *testing.T) {
	store := &fakeStore{lastSeen: t0}
	clk := clock.NewFake(t0)
	m, _ := newMonitor(store, clk)

	sweepAt(t, m, clk, 5*time.Second, 0, false)
	store.down = true
	sweepAt(t, m, clk, 10*time.Second, 0, true)
	sweepAt(t, m, clk, 40*time.Second, 0, true)
	store.down = false
	sweepAt(t, m, clk, 41*time.Second, 0, false) // 41 s of silence, but the monitor was blind for most of it
	sweepAt(t, m, clk, 56*time.Second, 0, false) // 15 s since it could see again
	sweepAt(t, m, clk, 57*time.Second, 1, false) // a real silence still ends in OFFLINE
}
