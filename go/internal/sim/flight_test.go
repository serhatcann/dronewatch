package sim

import (
	"testing"
	"time"

	"dronewatch/internal/contracts"
)

var t0 = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

// fly samples a drone every 2 s, as the agent does, for the given time.
func fly(d *Drone, dur time.Duration) []contracts.TelemetryFrame {
	var out []contracts.TelemetryFrame
	for t := time.Duration(0); t <= dur; t += 2 * time.Second {
		out = append(out, d.Telemetry(t0.Add(t)))
	}
	return out
}

func TestSameSeedSameFlight(t *testing.T) {
	a, b := fly(NewDrone(42, 7, true), time.Hour), fly(NewDrone(42, 7, true), time.Hour)
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("frame %d differs: %+v vs %+v", i, a[i], b[i])
		}
	}
	if c := fly(NewDrone(43, 7, true), 0); c[0] == a[0] {
		t.Error("a different seed gave the same first frame")
	}
	if c := fly(NewDrone(42, 8, true), 0); c[0] == a[0] {
		t.Error("a different drone gave the same first frame")
	}
}

// Every value stays physically possible and inside the server's validation ranges.
func TestFlightStaysWithinPhysicalBounds(t *testing.T) {
	for i := 1; i <= 40; i++ {
		for _, f := range fly(NewDrone(1, i, i%2 == 0), 2*time.Hour) {
			switch {
			case f.OpStatus != contracts.OpInFlight && f.OpStatus != contracts.OpCharging:
				t.Fatalf("drone %d: op_status %q", i, f.OpStatus)
			case f.BatteryPct < 0 || f.BatteryPct > 100:
				t.Fatalf("drone %d: battery %.1f", i, f.BatteryPct)
			case (f.OpStatus == contracts.OpCharging) != (f.AltM == 0):
				t.Fatalf("drone %d: %s at %.0f m", i, f.OpStatus, f.AltM)
			case f.MotorTempC < groundTempC-3 || f.MotorTempC > overheatTempC+3:
				t.Fatalf("drone %d: motor %.1f °C", i, f.MotorTempC)
			case f.SignalDBM > -60 || f.SignalDBM < -70:
				t.Fatalf("drone %d: signal %d dBm", i, f.SignalDBM)
			case f.Lat < 51.9 || f.Lat > 52.8 || f.Lon < 4.3 || f.Lon > 5.5:
				t.Fatalf("drone %d: position %f, %f", i, f.Lat, f.Lon)
			}
		}
	}
}

// A nominal drone flies and charges in turn, and never crosses an alert threshold (§3.6
// defaults), so it never raises an alert.
func TestNominalDroneNeverBreaches(t *testing.T) {
	for i := 1; i <= 20; i++ {
		seen := map[contracts.OpStatus]bool{}
		for _, f := range fly(NewDrone(1, i, false), 2*time.Hour) {
			seen[f.OpStatus] = true
			if f.BatteryPct < 20 || f.MotorTempC > 80 || f.SignalDBM < -90 {
				t.Fatalf("drone %d breached a threshold: %+v", i, f)
			}
		}
		if !seen[contracts.OpInFlight] || !seen[contracts.OpCharging] {
			t.Errorf("drone %d: statuses %v in 2 hours; want both flying and charging", i, seen)
		}
	}
}

// An anomalous drone's motor crosses the HIGH_MOTOR_TEMP trigger (80 °C) and then cools back
// within the clear threshold (75 °C), every overheat cycle.
func TestAnomalousDroneOverheatsAndRecovers(t *testing.T) {
	for i := 1; i <= 10; i++ {
		open, resolved := false, 0
		for _, f := range fly(NewDrone(1, i, true), 30*time.Minute) {
			switch {
			case f.MotorTempC > 80:
				open = true
			case open && f.MotorTempC <= 75:
				open, resolved = false, resolved+1
			}
		}
		if resolved < 5 { // one overheat every 5 minutes
			t.Errorf("drone %d: %d overheats resolved in 30 minutes; want 5 or more", i, resolved)
		}
	}
}

// Return to base: RETURNING_TO_BASE for the short flight home, then CHARGING. A drone that is
// already charging can't return, and says so.
func TestReturnToBaseFliesHomeThenCharges(t *testing.T) {
	d := NewDrone(42, 1, false)
	if f := d.Telemetry(t0); f.OpStatus != contracts.OpInFlight {
		t.Fatalf("drone starts %s; want IN_FLIGHT", f.OpStatus)
	}
	if err := d.ReturnToBase(); err != nil {
		t.Fatalf("ReturnToBase in flight: %v", err)
	}
	counts := map[contracts.OpStatus]int{}
	var last contracts.OpStatus
	for _, f := range fly(d, 30*time.Second)[1:] { // fly's first frame is t0 again: no time passes
		counts[f.OpStatus]++
		if last == contracts.OpCharging && f.OpStatus != contracts.OpCharging {
			t.Fatalf("went %s after charging; want it to stay on the charger", f.OpStatus)
		}
		last = f.OpStatus
	}
	// 20 s home at one frame per 2 s: the frames at 2 … 18 s are on the way, then it charges.
	if counts[contracts.OpReturningToBase] != 9 || last != contracts.OpCharging {
		t.Errorf("statuses %v, ending %s; want 9 frames RETURNING_TO_BASE, then CHARGING", counts, last)
	}
	if err := d.ReturnToBase(); err == nil {
		t.Error("ReturnToBase while charging succeeded; want an error")
	}
}
