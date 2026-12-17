// Package api serves the UI's REST endpoints (§3.3) and the health checks. Phase 8 adds the rest
// of §3.3.
package api

import (
	"context"
	"log/slog"
	"net/http"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/httpx"
)

type Store interface {
	Ping(ctx context.Context) error
	ListDrones(ctx context.Context) ([]contracts.DroneView, error)
}

type API struct {
	Store Store
	Log   *slog.Logger
}

func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/drones", a.listDrones)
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
