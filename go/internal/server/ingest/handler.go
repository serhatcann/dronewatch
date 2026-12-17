package ingest

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/platform/httpx"
	"dronewatch/internal/server/store"
)

// Store and Publisher are what the handler needs, so tests can pass fakes.
type Store interface {
	Ingest(ctx context.Context, b *contracts.IngestBatch, receivedAt time.Time) (store.IngestResult, error)
}

type Publisher interface {
	Publish(events []contracts.Event) // must not block (house rule 3)
}

// Handler serves POST /v1/ingest.
type Handler struct {
	Store Store
	Pub   Publisher
	Clock clock.Clock
	Log   *slog.Logger
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, rerr := Decode(w, r)
	if rerr != nil {
		h.Log.Warn("ingest rejected", "status", rerr.Status, "reason", rerr.Msg)
		httpx.WriteError(w, rerr.Status, rerr.Msg)
		return
	}
	res, err := h.Store.Ingest(r.Context(), b, h.Clock.Now())
	if err != nil {
		// The batch is fine but can't be stored now: 503 + Retry-After asks the agent to resend
		// the same batch, which the idempotency keys make safe (§3.2).
		h.Log.Error("ingest failed", "drone_id", b.DroneID, "err", err)
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, "storage unavailable, retry later")
		return
	}
	h.Pub.Publish(Events(res))
	httpx.WriteJSON(w, http.StatusOK, res.Response)
}

// Events lists one WebSocket event per new log line and frame, then the drone's state.
func Events(res store.IngestResult) []contracts.Event {
	events := make([]contracts.Event, 0, len(res.NewLogs)+len(res.NewFrames)+1)
	for _, l := range res.NewLogs {
		events = append(events, contracts.Event{Type: contracts.EventLog, Data: l})
	}
	for _, f := range res.NewFrames {
		events = append(events, contracts.Event{Type: contracts.EventTelemetry,
			Data: contracts.TelemetryEvent{DroneID: res.Drone.ID, BootID: res.BootID, TelemetryFrame: f}})
	}
	return append(events, contracts.Event{Type: contracts.EventDroneState, Data: res.Drone})
}
