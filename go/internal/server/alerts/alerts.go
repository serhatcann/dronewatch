// Package alerts holds the alert rules and their pure evaluation (§3.6).
package alerts

import (
	"fmt"
	"math"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/config"
)

// Rule is one alert type's thresholds. A value beyond Trigger opens an incident (or extends the
// open one); a value back within Clear resolves it. Clear sits inside Trigger, and a value
// between the two changes nothing, so a reading that hovers at the limit can't flap the alert
// open and shut (hysteresis).
type Rule struct {
	Type    contracts.AlertType
	Trigger float64
	Clear   float64
}

// value is the reading of f that the rule watches. An unknown type reads NaN, which neither
// breaches nor clears, so it never fires; RulesFromEnv only builds known types.
func (r Rule) value(f contracts.TelemetryFrame) float64 {
	switch r.Type {
	case contracts.AlertLowBattery:
		return f.BatteryPct
	case contracts.AlertHighMotorTemp:
		return f.MotorTempC
	case contracts.AlertWeakSignal:
		return float64(f.SignalDBM)
	}
	return math.NaN()
}

// high reports whether high values are the bad ones: true for motor temperature, false for
// battery and signal, which alert when they drop.
func (r Rule) high() bool { return r.Type == contracts.AlertHighMotorTemp }

func (r Rule) breached(v float64) bool {
	if r.high() {
		return v > r.Trigger
	}
	return v < r.Trigger
}

func (r Rule) cleared(v float64) bool {
	if r.high() {
		return v <= r.Clear
	}
	return v >= r.Clear
}

// worse returns the further of a and b from the safe side.
func (r Rule) worse(a, b float64) float64 {
	if r.high() {
		return max(a, b)
	}
	return min(a, b)
}

// RulesFromEnv reads the thresholds of the three rules, with the §3.6 defaults, and checks that
// each clear threshold sits on the safe side of its trigger.
func RulesFromEnv() ([]Rule, error) {
	specs := []struct {
		typ                  contracts.AlertType
		triggerKey, clearKey string
		trigger, clear       float64
	}{
		{contracts.AlertLowBattery, "ALERT_LOW_BATTERY_TRIGGER_PCT", "ALERT_LOW_BATTERY_CLEAR_PCT", 20, 25},
		{contracts.AlertHighMotorTemp, "ALERT_HIGH_MOTOR_TEMP_TRIGGER_C", "ALERT_HIGH_MOTOR_TEMP_CLEAR_C", 80, 75},
		{contracts.AlertWeakSignal, "ALERT_WEAK_SIGNAL_TRIGGER_DBM", "ALERT_WEAK_SIGNAL_CLEAR_DBM", -90, -85},
	}
	rules := make([]Rule, 0, len(specs))
	for _, s := range specs {
		trigger, err := config.Float(s.triggerKey, s.trigger)
		if err != nil {
			return nil, err
		}
		clear, err := config.Float(s.clearKey, s.clear)
		if err != nil {
			return nil, err
		}
		r := Rule{Type: s.typ, Trigger: trigger, Clear: clear}
		// A clear threshold beyond the trigger would make a value both breaching and clear.
		if r.worse(trigger, clear) != trigger {
			return nil, fmt.Errorf("%s (%g) must not be beyond %s (%g)", s.clearKey, clear, s.triggerKey, trigger)
		}
		rules = append(rules, r)
	}
	return rules, nil
}

// Change is an incident that a batch of frames opened, extended or resolved: its state after
// the batch. New means the batch opened it and it has no row yet; otherwise Alert.ID names the
// row to update. A resolved incident has Status RESOLVED.
type Change struct {
	Alert contracts.Alert
	New   bool
}

// Evaluate runs a drone's frames through the rules, against the drone's open incidents (at most
// one per type, as read under the drone's lock). The frames must be the ones that advanced the
// drone's state, in sequence order (state.Apply): duplicate and stale frames never reach the
// rules. It returns every incident the frames touched, rule by rule in the order of rules.
// A frame in the hysteresis band changes nothing, so an incident it alone touched is left out.
// Evaluate is pure: alert times are the frames' device times, and it reads no clock.
func Evaluate(droneID string, rules []Rule, open []contracts.Alert, frames []contracts.TelemetryFrame) []Change {
	var changes []Change
	for _, r := range rules {
		// inc is this rule's open incident as the frames change it; touched says it changed.
		var inc *Change
		for _, a := range open {
			if a.Type == r.Type {
				inc = &Change{Alert: a}
			}
		}
		touched := false
		for _, f := range frames {
			v := r.value(f)
			switch {
			case r.breached(v) && inc == nil:
				inc = &Change{New: true, Alert: contracts.Alert{
					DroneID: droneID, Type: r.Type, Status: contracts.AlertActive,
					OpenedAt: f.TS, LastBreachAt: f.TS, BreachCount: 1,
					Threshold: r.Trigger, TriggerValue: v, LastValue: v, PeakValue: v,
				}}
				touched = true
			case r.breached(v): // still beyond the trigger: the same incident, ACTIVE or ACKNOWLEDGED
				a := &inc.Alert
				a.LastBreachAt, a.LastValue, a.PeakValue = f.TS, v, r.worse(a.PeakValue, v)
				a.BreachCount++
				touched = true
			case r.cleared(v) && inc != nil:
				ts := f.TS
				inc.Alert.Status, inc.Alert.ResolvedAt, inc.Alert.LastValue = contracts.AlertResolved, &ts, v
				changes = append(changes, *inc)
				inc, touched = nil, false // a later breach in the same batch opens a new incident
			}
		}
		if inc != nil && touched {
			changes = append(changes, *inc)
		}
	}
	return changes
}
