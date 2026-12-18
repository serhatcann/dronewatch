// Package liveness marks drones OFFLINE when they stop reporting.
package liveness

import (
	"context"
	"log/slog"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
)

// Store is the one database operation the monitor needs.
type Store interface {
	MarkOffline(ctx context.Context, now, watchingSince time.Time, offlineAfter time.Duration) ([]contracts.DroneView, error)
}

type Publisher interface {
	Publish(events []contracts.Event) // must not block (house rule 3)
}

// Monitor sweeps the fleet on a ticker. It judges silence by the server's own receive times, so
// a drone's clock can't make it look dead or alive. OFFLINE → ONLINE is not the monitor's job:
// the next accepted ingest does that.
type Monitor struct {
	Store        Store
	Pub          Publisher
	Clock        clock.Clock
	Log          *slog.Logger
	StartedAt    time.Time     // when this server started: silence is counted from then at the earliest
	OfflineAfter time.Duration // the floor of the window; each drone's own is max(this, 3 × its reporting interval)
	Interval     time.Duration // time between sweeps

	watchingSince time.Time // StartedAt, or when a sweep first succeeded after failing
	blind         bool      // the last sweep failed: the monitor couldn't see the fleet
}

// Run sweeps every Interval until ctx is cancelled. A failed sweep is logged and the next tick
// tries again: the database may simply be down for a while.
func (m *Monitor) Run(ctx context.Context) {
	ticker := time.NewTicker(m.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := m.Sweep(ctx); err != nil && ctx.Err() == nil {
				m.Log.Warn("liveness sweep failed", "err", err)
			}
		}
	}
}

// Sweep marks every drone whose window has run out OFFLINE and publishes each one's new state.
// It returns how many drones it marked. Not safe for concurrent use: Run is its only caller.
//
// Silence is counted from watchingSince at the earliest. While sweeps fail, the database is
// unreachable and no ingest can be stored either, so every last_seen_at goes stale through no
// fault of the drones. The first sweep that works again therefore restarts the grace from now,
// as a server start does, and marks no one: each drone gets a full window to report.
func (m *Monitor) Sweep(ctx context.Context) (int, error) {
	now := m.Clock.Now()
	since := m.watchingSince
	switch {
	case m.blind:
		since = now
	case since.IsZero():
		since = m.StartedAt
	}
	drones, err := m.Store.MarkOffline(ctx, now, since, m.OfflineAfter)
	if err != nil {
		m.blind = true
		return 0, err
	}
	m.watchingSince, m.blind = since, false
	if len(drones) == 0 {
		return 0, nil
	}
	events := make([]contracts.Event, len(drones))
	for i, d := range drones {
		events[i] = contracts.Event{Type: contracts.EventDroneState, Data: d}
	}
	m.Pub.Publish(events)
	m.Log.Info("drones went offline", "count", len(drones))
	return len(drones), nil
}
