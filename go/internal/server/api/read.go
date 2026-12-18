package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/httpx"
	"dronewatch/internal/server/store"
)

// Bounds on the read endpoints, so every response is small whatever the query asks for.
const (
	historySpan     = time.Hour        // a telemetry history covers the last hour …
	historyBucket   = 10 * time.Second // … in 360 buckets
	maxAlerts       = 500
	defaultCommands = 20
	maxCommands     = 100
	defaultLogs     = 200
	maxLogs         = 1000
)

// getDrone serves GET /api/drones/{id}: the drone's latest state and its open alerts.
func (a *API) getDrone(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !contracts.ValidDroneID(id) {
		httpx.WriteError(w, http.StatusNotFound, "no such drone")
		return
	}
	d, err := a.Store.Drone(r.Context(), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "no such drone")
	case err != nil:
		a.storageError(w, "get drone", err)
	default:
		if d.Alerts == nil {
			d.Alerts = []contracts.Alert{}
		}
		httpx.WriteJSON(w, http.StatusOK, d)
	}
}

// droneTelemetry serves GET /api/drones/{id}/telemetry: the drone's last hour, averaged into
// 10 s buckets (date_bin), oldest first.
func (a *API) droneTelemetry(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !contracts.ValidDroneID(id) {
		httpx.WriteError(w, http.StatusNotFound, "no such drone")
		return
	}
	to := a.Clock.Now()
	points, err := a.Store.TelemetryHistory(r.Context(), id, to.Add(-historySpan), to, historyBucket)
	if err != nil {
		a.storageError(w, "telemetry history", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, nonNil(points))
}

// droneCommands serves GET /api/drones/{id}/commands?limit=20: the newest commands first.
func (a *API) droneCommands(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !contracts.ValidDroneID(id) {
		httpx.WriteError(w, http.StatusNotFound, "no such drone")
		return
	}
	limit, ok := limitParam(r.URL.Query().Get("limit"), defaultCommands, maxCommands)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "limit must be 1 to 100")
		return
	}
	cmds, err := a.Store.ListCommands(r.Context(), id, limit)
	if err != nil {
		a.storageError(w, "list commands", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, nonNil(cmds))
}

// listAlerts serves GET /api/alerts?status=ACTIVE,ACKNOWLEDGED&drone_id=: the alert feed and
// history, newest first. Both parameters are optional.
func (a *API) listAlerts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	drone := q.Get("drone_id")
	if drone != "" && !contracts.ValidDroneID(drone) {
		httpx.WriteError(w, http.StatusBadRequest, "drone_id is not a drone ID")
		return
	}
	var statuses []contracts.AlertStatus
	if s := q.Get("status"); s != "" {
		for part := range strings.SplitSeq(s, ",") {
			st := contracts.AlertStatus(strings.TrimSpace(part))
			if st != contracts.AlertActive && st != contracts.AlertAcknowledged && st != contracts.AlertResolved {
				httpx.WriteError(w, http.StatusBadRequest, "status must list ACTIVE, ACKNOWLEDGED or RESOLVED")
				return
			}
			statuses = append(statuses, st)
		}
	}
	alerts, err := a.Store.ListAlerts(r.Context(), drone, statuses, maxAlerts)
	if err != nil {
		a.storageError(w, "list alerts", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, nonNil(alerts))
}

// listLogs serves GET /api/logs?drone=&min_level=&source=&limit=200: the newest log lines that
// pass the filter, with the same meaning as the logs topic's filter.
func (a *API) listLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := contracts.LogFilter{Drone: q.Get("drone"), MinLevel: contracts.Level(q.Get("min_level")), Source: contracts.Source(q.Get("source"))}
	if !f.Valid() {
		httpx.WriteError(w, http.StatusBadRequest, "min_level must be DEBUG, INFO, WARN, ERROR or CRITICAL, and source kernel or agent")
		return
	}
	limit, ok := limitParam(q.Get("limit"), defaultLogs, maxLogs)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "limit must be 1 to 1000")
		return
	}
	logs, err := a.Store.ListLogs(r.Context(), f, limit)
	if err != nil {
		a.storageError(w, "list logs", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, nonNil(logs))
}

func (a *API) storageError(w http.ResponseWriter, what string, err error) {
	a.Log.Error(what, "err", err)
	httpx.WriteError(w, http.StatusServiceUnavailable, "storage unavailable")
}

// limitParam parses a limit between 1 and maxN, or returns def for "".
func limitParam(s string, def, maxN int) (int, bool) {
	if s == "" {
		return def, true
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 1 && n <= maxN
}

// nonNil makes an empty list encode as [] rather than null.
func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}
