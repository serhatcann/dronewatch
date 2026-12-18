package commands

import (
	"encoding/json"
	"slices"
	"testing"

	"dronewatch/internal/contracts"
)

const (
	pending   = contracts.CommandPending
	delivered = contracts.CommandDelivered
	completed = contracts.CommandCompleted
	failed    = contracts.CommandFailed
	timedOut  = contracts.CommandTimedOut
)

// The command state table, every (from, to) pair: true where the transition is allowed.
func TestStateMachine(t *testing.T) {
	all := []contracts.CommandStatus{pending, delivered, completed, failed, timedOut}
	allowed := map[[2]contracts.CommandStatus]bool{
		{pending, delivered}:   true, // the agent acknowledged receipt
		{pending, completed}:   true, // a result whose DELIVERED ack was lost
		{pending, failed}:      true,
		{pending, timedOut}:    true, // never picked up
		{delivered, completed}: true,
		{delivered, failed}:    true,
		{delivered, timedOut}:  true, // no result in time
	}
	for _, from := range all {
		for _, to := range all {
			got := slices.Contains(From(to), from)
			if want := allowed[[2]contracts.CommandStatus{from, to}]; got != want {
				t.Errorf("%s → %s allowed = %v; want %v", from, to, got, want)
			}
		}
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		typ    contracts.CommandType
		params string // "" sends no params
		want   string // stored params; "" means rejected
	}{
		{contracts.CommandReturnToBase, "", `{}`},
		{contracts.CommandReturnToBase, `{}`, `{}`},
		{contracts.CommandReturnToBase, `null`, `{}`},
		{contracts.CommandReturnToBase, `{"speed":3}`, ""},
		{contracts.CommandSetReportingInterval, `{"interval_s":5}`, `{"interval_s":5}`},
		{contracts.CommandSetReportingInterval, `{ "interval_s" : 120 }`, `{"interval_s":120}`}, // the drone judges the range
		{contracts.CommandSetReportingInterval, "", ""},
		{contracts.CommandSetReportingInterval, `{}`, ""},
		{contracts.CommandSetReportingInterval, `{"interval_s":2.5}`, ""},
		{contracts.CommandSetReportingInterval, `{"interval_s":"5"}`, ""},
		{contracts.CommandSetReportingInterval, `{"interval_s":5,"extra":1}`, ""},
		{"SELF_DESTRUCT", `{}`, ""},
		{"", "", ""},
	}
	for _, tt := range tests {
		got, err := Validate(tt.typ, json.RawMessage(tt.params))
		switch {
		case tt.want == "" && err == nil:
			t.Errorf("Validate(%s, %s) = %s; want an error", tt.typ, tt.params, got)
		case tt.want != "" && (err != nil || string(got) != tt.want):
			t.Errorf("Validate(%s, %s) = %s, %v; want %s", tt.typ, tt.params, got, err, tt.want)
		}
	}
}
