// Package commands holds the command service's rules (§3.6): which status changes are allowed,
// which commands are well formed, the Notifier that wakes the agents' long-polls, and the
// Sweeper that times commands out. The store applies the rules with conditional UPDATEs, and
// the api package serves the endpoints.
package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"dronewatch/internal/contracts"
)

// From lists the statuses a command may move to `to` from (§3.6):
//
//	PENDING              → DELIVERED            the agent acknowledged receipt
//	PENDING or DELIVERED → COMPLETED or FAILED  the agent reported a result
//	PENDING or DELIVERED → TIMED_OUT            the sweeper found the deadline passed
//
// A result may skip DELIVERED: the DELIVERED ack can be lost while the result gets through.
// Nothing leaves COMPLETED, FAILED or TIMED_OUT, and nothing moves back to PENDING, so From
// returns nil for those. The store puts this list in the WHERE of its conditional UPDATE, so the
// database applies a change only from an allowed status, however events race.
func From(to contracts.CommandStatus) []contracts.CommandStatus {
	switch to {
	case contracts.CommandDelivered:
		return []contracts.CommandStatus{contracts.CommandPending}
	case contracts.CommandCompleted, contracts.CommandFailed, contracts.CommandTimedOut:
		return []contracts.CommandStatus{contracts.CommandPending, contracts.CommandDelivered}
	}
	return nil
}

// Validate checks a new command's type and params and returns the params in the form they are
// stored: {} for RETURN_TO_BASE, {"interval_s":N} for SET_REPORTING_INTERVAL. It checks shape
// only. Whether a drone can do it (an interval it supports, a return while it is charging) is
// the drone's call, and it answers with FAILED.
func Validate(typ contracts.CommandType, params json.RawMessage) (json.RawMessage, error) {
	switch typ {
	case contracts.CommandReturnToBase:
		var none struct{}
		if err := decodeStrict(params, &none); err != nil {
			return nil, fmt.Errorf("RETURN_TO_BASE takes no params: %w", err)
		}
		return json.RawMessage(`{}`), nil
	case contracts.CommandSetReportingInterval:
		var p contracts.SetReportingIntervalParams
		if err := decodeStrict(params, &p); err != nil || p.IntervalS == nil {
			return nil, errors.New(`SET_REPORTING_INTERVAL needs params {"interval_s": <whole seconds>}`)
		}
		return json.Marshal(p)
	default:
		return nil, fmt.Errorf("unknown command type %q", typ)
	}
}

// decodeStrict decodes params into v, rejecting unknown fields. Missing params decode as {}.
func decodeStrict(params json.RawMessage, v any) error {
	if len(params) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
