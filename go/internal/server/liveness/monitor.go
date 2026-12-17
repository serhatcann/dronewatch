// Package liveness marks drones OFFLINE when they stop reporting (§3.6).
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
	MarkOffline(ctx context.Context, now, serverStart time.Time, offlineAfter time.Duration) ([]contracts.DroneView, error)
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
// It returns how many drones it marked.
func (m *Monitor) Sweep(ctx context.Context) (int, error) {
	drones, err := m.Store.MarkOffline(ctx, m.Clock.Now(), m.StartedAt, m.OfflineAfter)
	if err != nil || len(drones) == 0 {
		return 0, err
	}
	events := make([]contracts.Event, len(drones))
	for i, d := range drones {
		events[i] = contracts.Event{Type: contracts.EventDroneState, Data: d}
	}
	m.Pub.Publish(events)
	m.Log.Info("drones went offline", "count", len(drones))
	return len(drones), nil
}
