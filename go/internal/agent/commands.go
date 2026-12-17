package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"dronewatch/internal/agent/shipper"
	"dronewatch/internal/contracts"
)

// The command loop's limits.
const (
	pollWait         = 25 * time.Second // how long the server may hold a poll (§3.2)
	pollTimeout      = pollWait + 10*time.Second
	ackTimeout       = 10 * time.Second
	ackAttempts      = 4               // then the server's deadline decides the command's fate
	commandBackoff   = 5 * time.Second // retry ceiling: short, because a command waits on a 30 s deadline
	maxCommandsBody  = 64 << 10        // bytes of a poll response read at most
	rememberCommands = 64              // command IDs kept for dedupe
	minIntervalS     = 1               // SET_REPORTING_INTERVAL bounds, in seconds
	maxIntervalS     = 60
)

// commandResult is how a command ended on this drone.
type commandResult struct {
	status contracts.CommandStatus // COMPLETED or FAILED
	err    string                  // why it FAILED
}

// recentCommands remembers the results of the last rememberCommands commands, so that a command
// the server delivers again is acknowledged again but not executed again. It is a fixed ring:
// the oldest entry is forgotten. Owned by the command goroutine, so it has no lock.
type recentCommands struct {
	entries [rememberCommands]struct {
		id  string
		res commandResult
	}
	next int
}

func (r *recentCommands) lookup(id string) (commandResult, bool) {
	for _, e := range r.entries {
		if e.id != "" && e.id == id {
			return e.res, true
		}
	}
	return commandResult{}, false
}

func (r *recentCommands) add(id string, res commandResult) {
	r.entries[r.next].id, r.entries[r.next].res = id, res
	r.next = (r.next + 1) % rememberCommands
}

// runCommands long-polls the server for this drone's commands and handles them in order, until
// ctx ends. A failed poll is retried with backoff; meanwhile the server keeps the commands
// PENDING, and the ones whose deadline passes end TIMED_OUT there.
func (a *Agent) runCommands(ctx context.Context) {
	for failures := 0; ctx.Err() == nil; {
		cmds, err := a.pollCommands(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			wait := a.ship.RetryWait(failures, commandBackoff)
			failures++
			a.log.Warn("command poll failed", "err", err, "retry_in", wait.Round(time.Millisecond))
			if !sleep(ctx, wait) {
				return
			}
			continue
		}
		failures = 0
		for _, c := range cmds {
			a.handleCommand(ctx, c)
		}
	}
}

func (a *Agent) pollCommands(ctx context.Context) ([]contracts.AgentCommand, error) {
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	q := url.Values{"drone_id": {a.cfg.DroneID}, "wait": {pollWait.String()}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.CommandsURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.cfg.Shipper.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body := io.LimitReader(resp.Body, maxCommandsBody)
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, body) // drain, so the connection is reused
		return nil, fmt.Errorf("poll answered %d", resp.StatusCode)
	}
	var list contracts.AgentCommandList
	if err := json.NewDecoder(body).Decode(&list); err != nil {
		return nil, fmt.Errorf("decode commands: %w", err)
	}
	return list.Commands, nil
}

// handleCommand acknowledges receipt, executes the command and reports its result. Execution
// only changes the drone's state (a flight mode, an interval), so it is immediate and needs no
// goroutine of its own. A command seen before was delivered again because the server never got
// its result: the remembered result is reported again, and the command is not executed twice.
func (a *Agent) handleCommand(ctx context.Context, c contracts.AgentCommand) {
	if res, seen := a.recent.lookup(c.ID); seen {
		a.ack(ctx, c.ID, res)
		return
	}
	a.ack(ctx, c.ID, commandResult{status: contracts.CommandDelivered})
	res := a.execute(c)
	a.recent.add(c.ID, res)
	if res.status == contracts.CommandFailed {
		a.log.Warn("command failed", "command_id", c.ID, "type", c.Type, "reason", res.err)
	} else {
		a.log.Info("command completed", "command_id", c.ID, "type", c.Type)
	}
	a.ack(ctx, c.ID, res)
}

func (a *Agent) execute(c contracts.AgentCommand) commandResult {
	var err error
	switch c.Type {
	case contracts.CommandReturnToBase:
		err = a.env.ReturnToBase()
	case contracts.CommandSetReportingInterval:
		err = a.setReportingInterval(c.Params)
	default:
		err = fmt.Errorf("unknown command type %q", c.Type)
	}
	if err != nil {
		return commandResult{status: contracts.CommandFailed, err: err.Error()}
	}
	return commandResult{status: contracts.CommandCompleted}
}

// setReportingInterval changes how often telemetry is sampled. Poll picks it up at once.
func (a *Agent) setReportingInterval(params json.RawMessage) error {
	var p contracts.SetReportingIntervalParams
	if err := json.Unmarshal(params, &p); err != nil || p.IntervalS == nil {
		return errors.New(`params must be {"interval_s": <seconds>}`)
	}
	s := *p.IntervalS
	if s < minIntervalS || s > maxIntervalS {
		return fmt.Errorf("interval_s must be %d to %d, got %d", minIntervalS, maxIntervalS, s)
	}
	a.interval.Store(int64(time.Duration(s) * time.Second))
	return nil
}

// ack reports a command's status to the server, retrying a failed attempt a few times with
// backoff. A 409 means the command has already ended on the server (it timed out, say), so
// there is nothing to retry. If every attempt fails, the server decides: a PENDING command is
// returned by the next poll and its result acked again; otherwise its deadline ends it.
func (a *Agent) ack(ctx context.Context, id string, res commandResult) {
	ack := contracts.CommandAck{Status: res.status, TS: a.clk.Now().UTC()}
	if res.err != "" {
		ack.Error = &res.err
	}
	body, err := json.Marshal(ack)
	if err != nil { // can't happen for this type
		return
	}
	for attempt := 0; ; attempt++ {
		code, err := a.postAck(ctx, id, body)
		switch {
		case err == nil && code/100 == 2:
			return
		case err == nil && code == http.StatusConflict:
			a.log.Warn("command already ended on the server", "command_id", id, "ack", res.status)
			return
		case err == nil && !shipper.Retryable(code):
			a.log.Error("command ack rejected", "command_id", id, "ack", res.status, "status", code)
			return
		case ctx.Err() != nil:
			return
		case attempt == ackAttempts-1:
			a.log.Warn("command ack failed", "command_id", id, "ack", res.status, "status", code, "err", err)
			return
		}
		if !sleep(ctx, a.ship.RetryWait(attempt, commandBackoff)) {
			return
		}
	}
}

func (a *Agent) postAck(ctx context.Context, id string, body []byte) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, ackTimeout)
	defer cancel()
	u := a.cfg.CommandsURL + "/" + url.PathEscape(id) + "/ack"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.cfg.Shipper.Client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxCommandsBody)) // drain, so the connection is reused
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// sleep waits for d, and reports false if ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
