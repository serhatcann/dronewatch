package ingest

import (
	"context"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/platform/httpx"
	"dronewatch/internal/server/alerts"
	"dronewatch/internal/server/store"
)

// Store and Publisher are what the handler needs, so tests can pass fakes.
type Store interface {
	Ingest(ctx context.Context, b *contracts.IngestBatch, rules []alerts.Rule, receivedAt time.Time) (store.IngestResult, error)
}

type Publisher interface {
	Publish(events []contracts.Event) // must not block (house rule 3)
}

// Handler serves POST /v1/ingest. Build it with NewHandler.
type Handler struct {
	store    Store
	pub      Publisher
	clock    clock.Clock
	log      *slog.Logger
	rules    []alerts.Rule
	timeout  time.Duration
	slots    chan struct{} // one token per transaction allowed to run at once
	accepted atomic.Uint64 // requests that got a slot and ran their transaction
	shed     atomic.Uint64 // requests answered 503 because every slot was taken
}

// NewHandler returns a handler that evaluates rules on every batch, lets at most maxInflight
// transactions run at once and gives each one timeout to finish. Size maxInflight below the
// database pool, so that reads, the liveness monitor and the command service can still get a
// connection when ingest is saturated.
func NewHandler(s Store, pub Publisher, clk clock.Clock, log *slog.Logger, rules []alerts.Rule, maxInflight int, timeout time.Duration) *Handler {
	return &Handler{store: s, pub: pub, clock: clk, log: log, rules: rules, timeout: timeout, slots: make(chan struct{}, maxInflight)}
}

// Shed is how many requests were turned away with 503 because the server was at capacity.
func (h *Handler) Shed() uint64 { return h.shed.Load() }

// Accepted is how many requests got a slot. With Shed, it tells the liveness monitor whether
// ingest is keeping up.
func (h *Handler) Accepted() uint64 { return h.accepted.Load() }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, rerr := Decode(w, r, h.clock.Now())
	if rerr != nil {
		h.log.Warn("ingest rejected", "status", rerr.Status, "reason", rerr.Msg)
		httpx.WriteError(w, rerr.Status, rerr.Msg)
		return
	}

	// Load shedding: take a slot or answer 503 at once. A handler never waits for one, so a
	// flood costs the server a cheap rejection each, and the agent retries the same batch (the
	// idempotency keys make that safe). The slot is taken after decoding: a slow upload doesn't
	// hold a database slot, and a malformed request never takes one.
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
		h.accepted.Add(1)
	default:
		h.shed.Add(1)
		h.log.Debug("ingest shed", "drone_id", b.DroneID)
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, "server busy, retry later")
		return
	}

	// A batch stuck behind a lock or a slow database must not hold its slot for ever.
	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()
	res, err := h.store.Ingest(ctx, b, h.rules, h.clock.Now())
	if err != nil {
		// The batch is fine but can't be stored now: 503 + Retry-After asks the agent to resend
		// the same batch, which the idempotency keys make safe.
		h.log.Error("ingest failed", "drone_id", b.DroneID, "err", err)
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, "storage unavailable, retry later")
		return
	}
	// The transaction has committed; only now is it safe to announce it.
	if events := Events(res); len(events) > 0 {
		h.pub.Publish(events)
	}
	httpx.WriteJSON(w, http.StatusOK, res.Response)
}

// Events lists one WebSocket event per new log line and per alert the batch wrote, then the
// drone's state if the batch changed it. The state carries the latest telemetry values, so
// accepted frames are not published one by one. A batch that only repeats known records
// publishes nothing.
func Events(res store.IngestResult) []contracts.Event {
	events := make([]contracts.Event, 0, len(res.NewLogs)+len(res.Alerts)+1)
	for _, l := range res.NewLogs {
		events = append(events, contracts.Event{Type: contracts.EventLog, Data: l})
	}
	for _, a := range res.Alerts {
		events = append(events, contracts.Event{Type: contracts.EventAlert, Data: a})
	}
	if res.Drone != nil {
		events = append(events, contracts.Event{Type: contracts.EventDroneState, Data: *res.Drone})
	}
	return events
}
