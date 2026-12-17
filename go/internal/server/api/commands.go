package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/httpx"
	"dronewatch/internal/server/commands"
	"dronewatch/internal/server/store"
)

// Limits on the command endpoints.
const (
	maxCommandBody    = 4 << 10 // bytes, of a create or an ack request
	maxIdempotencyKey = 128     // bytes
	maxPolledCommands = 16      // commands per poll response; more wait for the next poll
	// maxPollWait is the longest a long-poll is held. It must stay below the server's
	// ReadTimeout (30 s): past that, net/http cancels the request.
	maxPollWait = 25 * time.Second
	// maxLongPolls bounds the long-polls held at once: one per drone, for a fleet of up to
	// 9,000 plus room for reconnects. It also bounds the Notifier's map.
	maxLongPolls = 10_000
)

// createCommand queues a command for a drone (§3.3): 202 with the command. The Idempotency-Key
// header is required, and a repeated key returns the command it created the first time, so an
// operator's retried click doesn't send a second command. Only a new command wakes the drone's
// long-poll and is published.
func (a *API) createCommand(w http.ResponseWriter, r *http.Request) {
	drone := r.PathValue("id")
	if !contracts.ValidDroneID(drone) {
		httpx.WriteError(w, http.StatusNotFound, "no such drone")
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" || len(key) > maxIdempotencyKey {
		httpx.WriteError(w, http.StatusBadRequest, "an Idempotency-Key header of 1 to 128 characters is required")
		return
	}
	var req contracts.CreateCommandRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCommandBody)).Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, `body must be {"type": "…", "params": {…}}`)
		return
	}
	params, err := commands.Validate(req.Type, req.Params)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	now := a.Clock.Now()
	cmd, created, err := a.Store.CreateCommand(r.Context(), drone, key, req.Type, params, now, now.Add(a.DeliverTimeout))
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "no such drone")
		return
	case err != nil:
		a.Log.Error("create command", "drone_id", drone, "err", err)
		httpx.WriteError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if created {
		a.notify.Notify(drone)
		a.Pub.Publish([]contracts.Event{{Type: contracts.EventCommand, Data: cmd}})
		a.Log.Info("command created", "command_id", cmd.ID, "drone_id", drone, "type", cmd.Type)
	}
	httpx.WriteJSON(w, http.StatusAccepted, cmd)
}

// pollCommands is the agent's long-poll (§3.2). It answers at once if the drone has PENDING
// commands within their deadline, and otherwise holds the request until one is created or
// `wait` (default and maximum 25 s) runs out. A command stays PENDING until it is acknowledged,
// so a response lost on the way is returned again by the next poll.
func (a *API) pollCommands(w http.ResponseWriter, r *http.Request) {
	drone := r.URL.Query().Get("drone_id")
	if !contracts.ValidDroneID(drone) {
		httpx.WriteError(w, http.StatusBadRequest, "drone_id is required")
		return
	}
	wait := maxPollWait
	if s := r.URL.Query().Get("wait"); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "wait must be a duration such as 25s")
			return
		}
		wait = min(d, maxPollWait)
	}
	if a.polling.Add(1) > maxLongPolls {
		a.polling.Add(-1)
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, "too many open polls")
		return
	}
	defer a.polling.Add(-1)

	cmds, err := a.waitForCommands(r.Context(), drone, wait)
	if err != nil {
		if r.Context().Err() == nil { // the agent is still there: tell it to retry
			a.Log.Error("poll commands", "drone_id", drone, "err", err)
			httpx.WriteError(w, http.StatusServiceUnavailable, "storage unavailable")
		}
		return
	}
	list := contracts.AgentCommandList{Commands: make([]contracts.AgentCommand, len(cmds))}
	for i, c := range cmds {
		list.Commands[i] = contracts.AgentCommand{ID: c.ID, Type: c.Type, Params: c.Params, CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt}
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

// waitForCommands returns the drone's pending commands as soon as it has any, or none once wait
// has passed or the server is stopping.
func (a *API) waitForCommands(ctx context.Context, drone string, wait time.Duration) ([]contracts.Command, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		cmds, woken, err := a.pendingOrWait(ctx, drone, timer.C)
		if !woken {
			return cmds, err
		}
	}
}

// pendingOrWait returns the drone's pending commands if it has any. If not, it waits: woken is
// true when a command was created meanwhile and the caller should read again.
//
// It registers with the Notifier before it reads, not after. A command created between the read
// and the wait has then already closed the channel this call waits on, so it can't be missed.
func (a *API) pendingOrWait(ctx context.Context, drone string, expired <-chan time.Time) (cmds []contracts.Command, woken bool, err error) {
	wake, done := a.notify.Wait(drone)
	defer done()
	cmds, err = a.Store.PendingCommands(ctx, drone, a.Clock.Now(), maxPolledCommands)
	if err != nil || len(cmds) > 0 {
		return cmds, false, err
	}
	select {
	case <-wake:
		return nil, true, nil
	case <-expired:
	case <-a.Stopping:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	return nil, false, nil
}

// ackCommand applies an agent's ack (§3.2, §3.6): 200 with the command when the status was
// applied or the command already had it; 409 when the command has already ended in another
// status (for example TIMED_OUT), and the late result is only logged; 404 for an unknown
// command. Only a real change is published.
func (a *API) ackCommand(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		httpx.WriteError(w, http.StatusNotFound, "no such command")
		return
	}
	var ack contracts.CommandAck
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCommandBody)).Decode(&ack); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, `body must be {"status": "…", "error": …, "ts": "…"}`)
		return
	}
	switch ack.Status {
	case contracts.CommandDelivered, contracts.CommandCompleted, contracts.CommandFailed:
	default:
		httpx.WriteError(w, http.StatusBadRequest, "status must be DELIVERED, COMPLETED or FAILED")
		return
	}
	errMsg := ack.Error
	if ack.Status != contracts.CommandFailed {
		errMsg = nil
	}

	now := a.Clock.Now()
	cmd, changed, err := a.Store.AckCommand(r.Context(), id, ack.Status, errMsg, now, now.Add(a.ExecTimeout))
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "no such command")
		return
	case errors.Is(err, store.ErrCommandEnded):
		a.Log.Info("late command ack ignored", "command_id", id, "ack", ack.Status, "status", cmd.Status)
		httpx.WriteError(w, http.StatusConflict, "command has already ended as "+string(cmd.Status))
		return
	case err != nil:
		a.Log.Error("acknowledge command", "command_id", id, "err", err)
		httpx.WriteError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if changed {
		a.Pub.Publish([]contracts.Event{{Type: contracts.EventCommand, Data: cmd}})
	}
	httpx.WriteJSON(w, http.StatusOK, cmd)
}
