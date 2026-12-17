// Package api serves the UI's REST endpoints (§3.3), the agents' command endpoints (§3.2) and
// the health checks.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/platform/httpx"
	"dronewatch/internal/server/commands"
	"dronewatch/internal/server/store"
)

type Store interface {
	Ping(ctx context.Context) error
	ListDrones(ctx context.Context) ([]contracts.DroneView, error)
	AckAlert(ctx context.Context, id, operator string, at time.Time) (contracts.Alert, bool, error)
	CreateCommand(ctx context.Context, drone, key string, typ contracts.CommandType, params json.RawMessage,
		at, expiresAt time.Time) (contracts.Command, bool, error)
	PendingCommands(ctx context.Context, drone string, now time.Time, limit int) ([]contracts.Command, error)
	AckCommand(ctx context.Context, id string, status contracts.CommandStatus, errMsg *string,
		at, execDeadline time.Time) (contracts.Command, bool, error)
}

type Publisher interface {
	Publish(events []contracts.Event) // must not block (house rule 3)
}

type API struct {
	Store Store
	Pub   Publisher
	Clock clock.Clock
	Log   *slog.Logger

	DeliverTimeout time.Duration   // a new command must be delivered within this (§3.6)
	ExecTimeout    time.Duration   // a delivered command must report a result within this
	Stopping       <-chan struct{} // closed when the server shuts down: open long-polls answer at once

	notify  commands.Notifier // wakes the long-polls when a command is created
	polling atomic.Int64      // open long-polls, for the maxLongPolls cap
}

// Limits on POST /api/alerts/{id}/ack.
const (
	maxAckBody     = 1 << 10 // bytes
	maxOperatorLen = 64      // characters
)

func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/drones", a.listDrones)
	mux.HandleFunc("POST /api/alerts/{id}/ack", a.ackAlert)
	mux.HandleFunc("POST /api/drones/{id}/commands", a.createCommand)
	mux.HandleFunc("GET /v1/agent/commands", a.pollCommands)
	mux.HandleFunc("POST /v1/agent/commands/{id}/ack", a.ackCommand)
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.HandleFunc("GET /readyz", a.readyz)
}

func (a *API) listDrones(w http.ResponseWriter, r *http.Request) {
	drones, err := a.Store.ListDrones(r.Context())
	if err != nil {
		a.Log.Error("list drones", "err", err)
		httpx.WriteError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if drones == nil {
		drones = []contracts.DroneView{} // [] rather than null
	}
	httpx.WriteJSON(w, http.StatusOK, drones)
}

// healthz: the process is up. It never checks the database, so a database outage doesn't get
// the server restarted.
func (a *API) healthz(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz: the server can do its job, which needs the database.
func (a *API) readyz(w http.ResponseWriter, r *http.Request) {
	if err := a.Store.Ping(r.Context()); err != nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// ackAlert acknowledges an alert (§3.3, §3.6): 200 with the alert, also when it was already
// acknowledged; 409 when it is RESOLVED; 404 when there is no such alert. Only a real change is
// published. An acknowledgement leaves the alert open, so the drone's display status, and
// therefore its drone_state, doesn't change.
func (a *API) ackAlert(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		httpx.WriteError(w, http.StatusNotFound, "no such alert")
		return
	}
	var req contracts.AckAlertRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAckBody)).Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "body must be {\"operator\": \"…\"}")
		return
	}
	operator := strings.TrimSpace(req.Operator)
	if operator == "" || utf8.RuneCountInString(operator) > maxOperatorLen {
		httpx.WriteError(w, http.StatusBadRequest, "operator must be 1 to 64 characters")
		return
	}

	alert, changed, err := a.Store.AckAlert(r.Context(), id, operator, a.Clock.Now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "no such alert")
		return
	case errors.Is(err, store.ErrAlertResolved):
		httpx.WriteError(w, http.StatusConflict, "alert is already resolved")
		return
	case err != nil:
		a.Log.Error("acknowledge alert", "alert_id", id, "err", err)
		httpx.WriteError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if changed {
		a.Pub.Publish([]contracts.Event{{Type: contracts.EventAlert, Data: alert}})
	}
	httpx.WriteJSON(w, http.StatusOK, alert)
}
