package commands

import (
	"context"
	"log/slog"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
)

// Store is the one database operation the sweeper needs.
type Store interface {
	TimeOutCommands(ctx context.Context, now time.Time) ([]contracts.Command, error)
}

type Publisher interface {
	Publish(events []contracts.Event) // must not block (house rule 3)
}

// Sweeper ends the commands whose deadline has passed: PENDING ones that no agent picked up,
// and DELIVERED ones that never reported a result. Both become TIMED_OUT (§3.6).
type Sweeper struct {
	Store    Store
	Pub      Publisher
	Clock    clock.Clock
	Log      *slog.Logger
	Interval time.Duration // time between sweeps
}

// Run sweeps every Interval until ctx is cancelled. A failed sweep is logged, and the next tick
// tries again.
func (s *Sweeper) Run(ctx context.Context) {
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
				s.Log.Warn("command sweep failed", "err", err)
			}
		}
	}
}

// Sweep times out every command past its deadline, publishes each one, and returns how many
// it timed out.
func (s *Sweeper) Sweep(ctx context.Context) (int, error) {
	timedOut, err := s.Store.TimeOutCommands(ctx, s.Clock.Now())
	if err != nil || len(timedOut) == 0 {
		return 0, err
	}
	events := make([]contracts.Event, len(timedOut))
	for i, c := range timedOut {
		events[i] = contracts.Event{Type: contracts.EventCommand, Data: c}
	}
	s.Pub.Publish(events)
	s.Log.Info("commands timed out", "count", len(timedOut))
	return len(timedOut), nil
}
