package alerts_test

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/server/alerts"
	"dronewatch/internal/server/state"
)

var (
	t0    = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rules = []alerts.Rule{
		{Type: contracts.AlertLowBattery, Trigger: 20, Clear: 25},
		{Type: contracts.AlertHighMotorTemp, Trigger: 80, Clear: 75},
		{Type: contracts.AlertWeakSignal, Trigger: -90, Clear: -85},
	}
)

// healthy is a frame at seq that breaches nothing, stamped seq seconds after t0.
func healthy(seq uint64) contracts.TelemetryFrame {
	return contracts.TelemetryFrame{Seq: seq, TS: t0.Add(time.Duration(seq) * time.Second),
		BatteryPct: 80, SignalDBM: -60, MotorTempC: 40, OpStatus: contracts.OpInFlight}
}

func temp(seq uint64, c float64) contracts.TelemetryFrame {
	f := healthy(seq)
	f.MotorTempC = c
	return f
}

func battery(seq uint64, pct float64) contracts.TelemetryFrame {
	f := healthy(seq)
	f.BatteryPct = pct
	return f
}

func signal(seq uint64, dbm int) contracts.TelemetryFrame {
	f := healthy(seq)
	f.SignalDBM = dbm
	return f
}

// batch is one ingest of frames. ack: an operator acknowledges the open incidents first.
type batch struct {
	ack    bool
	frames []contracts.TelemetryFrame
}

func frames(fs ...contracts.TelemetryFrame) batch { return batch{frames: fs} }

func ackThen(fs ...contracts.TelemetryFrame) batch { return batch{ack: true, frames: fs} }

// run plays batches the way the ingest transaction does: state.Apply picks the frames that are
// newer than the drone's state, and Evaluate runs them against the open incidents. The slice
// all stands in for the alerts table. It returns every incident and how many writes it took.
func run(batches []batch) (all []contracts.Alert, writes int) {
	var last *state.Last
	for _, b := range batches {
		if b.ack {
			for i := range all {
				if all[i].Status == contracts.AlertActive {
					op := "ops"
					all[i].Status, all[i].AcknowledgedBy = contracts.AlertAcknowledged, &op
				}
			}
		}
		applied := state.Apply(last, "run-1", b.frames)
		last = applied.Last
		var open []contracts.Alert
		for _, a := range all {
			if a.Status != contracts.AlertResolved {
				open = append(open, a)
			}
		}
		for _, c := range alerts.Evaluate("drn-0001", rules, open, applied.Applied) {
			writes++
			if c.New {
				c.Alert.ID = strconv.Itoa(len(all) + 1)
				all = append(all, c.Alert)
				continue
			}
			for i := range all {
				if all[i].ID == c.Alert.ID {
					all[i] = c.Alert
				}
			}
		}
	}
	return all, writes
}

// summary is the part of an incident the table checks.
func summary(a contracts.Alert) string {
	s := fmt.Sprintf("%s %s n=%d peak=%g", a.Type, a.Status, a.BreachCount, a.PeakValue)
	if a.AcknowledgedBy != nil {
		s += " acked"
	}
	return s
}

func TestEvaluate(t *testing.T) {
	cases := []struct {
		name    string
		batches []batch
		want    []string // every incident, oldest first
		writes  int      // rows inserted or updated: frames in the hysteresis band cost none
	}{
		{
			name:    "healthy frames raise nothing",
			batches: []batch{frames(healthy(1), healthy(2))},
		},
		{
			name:    "breach opens an incident",
			batches: []batch{frames(temp(1, 85))},
			want:    []string{"HIGH_MOTOR_TEMP ACTIVE n=1 peak=85"}, writes: 1,
		},
		{
			name:    "a value at the trigger is not a breach",
			batches: []batch{frames(temp(1, 80), battery(2, 20), signal(3, -90))},
		},
		{
			name:    "continued breach extends the same incident",
			batches: []batch{frames(temp(1, 85)), frames(temp(2, 92)), frames(temp(3, 88))},
			want:    []string{"HIGH_MOTOR_TEMP ACTIVE n=3 peak=92"}, writes: 3,
		},
		{
			name:    "values in the band neither flap nor write",
			batches: []batch{frames(temp(1, 85)), frames(temp(2, 78)), frames(temp(3, 76)), frames(temp(4, 79.9))},
			want:    []string{"HIGH_MOTOR_TEMP ACTIVE n=1 peak=85"}, writes: 1,
		},
		{
			name:    "a value in the band opens nothing",
			batches: []batch{frames(temp(1, 78))},
		},
		{
			name:    "recovery to the clear threshold resolves",
			batches: []batch{frames(temp(1, 85)), frames(temp(2, 78)), frames(temp(3, 75))},
			want:    []string{"HIGH_MOTOR_TEMP RESOLVED n=1 peak=85"}, writes: 2,
		},
		{
			name:    "an acknowledged incident stays acknowledged while it breaches",
			batches: []batch{frames(temp(1, 85)), ackThen(temp(2, 90))},
			want:    []string{"HIGH_MOTOR_TEMP ACKNOWLEDGED n=2 peak=90 acked"}, writes: 2,
		},
		{
			name:    "acknowledge, then recovery resolves",
			batches: []batch{frames(temp(1, 85)), ackThen(temp(2, 70))},
			want:    []string{"HIGH_MOTOR_TEMP RESOLVED n=1 peak=85 acked"}, writes: 2,
		},
		{
			// seq 1 arrives after seq 2: it is stale, so its recovered value resolves nothing.
			name:    "stale frame ignored",
			batches: []batch{frames(temp(2, 85)), frames(temp(1, 60))},
			want:    []string{"HIGH_MOTOR_TEMP ACTIVE n=1 peak=85"}, writes: 1,
		},
		{
			name:    "a new breach after resolution opens a new incident",
			batches: []batch{frames(temp(1, 85)), frames(temp(2, 70)), frames(temp(3, 90))},
			want:    []string{"HIGH_MOTOR_TEMP RESOLVED n=1 peak=85", "HIGH_MOTOR_TEMP ACTIVE n=1 peak=90"}, writes: 3,
		},
		{
			// Delivered newest first, as after an outage: Apply sorts by seq, so the incidents
			// come out in device order.
			name:    "one batch can open, resolve and reopen",
			batches: []batch{frames(temp(3, 90), temp(2, 70), temp(1, 85))},
			want:    []string{"HIGH_MOTOR_TEMP RESOLVED n=1 peak=85", "HIGH_MOTOR_TEMP ACTIVE n=1 peak=90"}, writes: 2,
		},
		{
			name:    "low battery: low values breach, the peak is the lowest",
			batches: []batch{frames(battery(1, 19)), frames(battery(2, 17.5)), frames(battery(3, 24)), frames(battery(4, 25))},
			want:    []string{"LOW_BATTERY RESOLVED n=2 peak=17.5"}, writes: 3,
		},
		{
			name:    "weak signal",
			batches: []batch{frames(signal(1, -91)), frames(signal(2, -97)), frames(signal(3, -86))},
			want:    []string{"WEAK_SIGNAL ACTIVE n=2 peak=-97"}, writes: 2,
		},
		{
			name:    "rules are independent",
			batches: []batch{frames(temp(1, 85)), frames(battery(2, 10)), frames(healthy(3))},
			want:    []string{"HIGH_MOTOR_TEMP RESOLVED n=1 peak=85", "LOW_BATTERY RESOLVED n=1 peak=10"}, writes: 4,
		},
	}
	for _, c := range cases {
		all, writes := run(c.batches)
		var got []string
		for _, a := range all {
			got = append(got, summary(a))
		}
		if fmt.Sprint(got) != fmt.Sprint(c.want) || writes != c.writes {
			t.Errorf("%s:\n got  %q, %d writes\n want %q, %d writes", c.name, got, writes, c.want, c.writes)
		}
	}
}

func TestEvaluateRecordsDeviceTimesAndValues(t *testing.T) {
	all, _ := run([]batch{frames(temp(1, 85), temp(2, 91)), frames(temp(3, 74.5))})
	if len(all) != 1 {
		t.Fatalf("got %d incidents; want 1", len(all))
	}
	a := all[0]
	if a.DroneID != "drn-0001" || a.Threshold != 80 || a.TriggerValue != 85 || a.LastValue != 74.5 {
		t.Errorf("drone %s, threshold %g, trigger %g, last %g; want drn-0001, 80, 85, 74.5",
			a.DroneID, a.Threshold, a.TriggerValue, a.LastValue)
	}
	if !a.OpenedAt.Equal(t0.Add(time.Second)) || !a.LastBreachAt.Equal(t0.Add(2*time.Second)) ||
		a.ResolvedAt == nil || !a.ResolvedAt.Equal(t0.Add(3*time.Second)) {
		t.Errorf("opened %v, last breach %v, resolved %v; want the frames' device times", a.OpenedAt, a.LastBreachAt, a.ResolvedAt)
	}
}

func TestEvaluateDoesNotModifyTheOpenAlerts(t *testing.T) {
	open := []contracts.Alert{{ID: "1", Type: contracts.AlertHighMotorTemp, Status: contracts.AlertActive, BreachCount: 1, PeakValue: 85}}
	alerts.Evaluate("drn-0001", rules, open, []contracts.TelemetryFrame{temp(1, 90), temp(2, 70)})
	if open[0].BreachCount != 1 || open[0].Status != contracts.AlertActive {
		t.Errorf("Evaluate changed its input: %+v", open[0])
	}
}

func TestRulesFromEnv(t *testing.T) {
	got, err := alerts.RulesFromEnv()
	if err != nil || fmt.Sprint(got) != fmt.Sprint(rules) {
		t.Fatalf("defaults: got %v, %v; want %v", got, err, rules)
	}

	t.Setenv("ALERT_HIGH_MOTOR_TEMP_TRIGGER_C", "90")
	t.Setenv("ALERT_HIGH_MOTOR_TEMP_CLEAR_C", "85")
	got, err = alerts.RulesFromEnv()
	if err != nil || got[1].Trigger != 90 || got[1].Clear != 85 {
		t.Errorf("override: got %v, %v", got, err)
	}

	// A clear threshold beyond the trigger would make one value both breach and clear.
	t.Setenv("ALERT_LOW_BATTERY_CLEAR_PCT", "15")
	if _, err := alerts.RulesFromEnv(); err == nil {
		t.Error("battery clear below its trigger: want an error")
	}
	t.Setenv("ALERT_LOW_BATTERY_CLEAR_PCT", "lots")
	if _, err := alerts.RulesFromEnv(); err == nil {
		t.Error("a non-number: want an error")
	}
}
