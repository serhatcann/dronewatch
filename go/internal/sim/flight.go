package sim

import (
	"errors"
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"dronewatch/internal/contracts"
)

// The model's constants. A nominal drone stays inside every alert threshold (§3.6 defaults:
// battery 20 %, motor 80 °C, signal −90 dBm).
const (
	drainPerSec  = 0.05 // battery % per second in flight: from 100 % to returnAtPct in about 23 min
	chargePerSec = 0.5  // battery % per second on the charger: back to full in about 2.5 min
	returnAtPct  = 30.0
	returnSecs   = 20.0 // a commanded return to base: this long a flight home, then the drone charges
	returnAltM   = 60.0

	flightTempC   = 50.0
	groundTempC   = 30.0
	overheatTempC = 95.0
	overheatEvery = 300.0 // seconds: an anomalous drone overheats once every 5 minutes …
	overheatSecs  = 120.0 // … heating up for the first half of this, cooling down for the second

	maxStep = 10 * time.Second // a longer gap between samples is simulated as this long
)

// Drone is one simulated drone at its base. It flies until its battery runs low, charges, and
// flies again. An anomalous drone's motor also overheats now and then: its temperature climbs to
// about 95 °C and falls back, which opens a HIGH_MOTOR_TEMP alert that then resolves. An
// operator can order it home (ReturnToBase): it reports RETURNING_TO_BASE for a short flight,
// then charges.
//
// The model advances only when Telemetry is called, by the time since the previous call. Given
// the same seed, index and call times, it returns the same frames. It implements agent.Env and
// is safe for concurrent use.
type Drone struct {
	mu        sync.Mutex
	rng       *rand.Rand
	anomalous bool
	home      contracts.Location

	last       time.Time // when Telemetry last advanced the model
	clock      float64   // seconds into the overheat cycle
	charging   bool
	returnLeft float64 // seconds of a commanded flight home still to go; 0 when not returning
	battery    float64
}

// NewDrone builds drone index of the fleet, deterministically from seed and index. Bases are
// spread around Amsterdam, and each drone starts at its own point of the battery and overheat
// cycles, so the fleet doesn't change in step.
func NewDrone(seed uint64, index int, anomalous bool) *Drone {
	rng := rand.New(rand.NewPCG(seed, uint64(index)))
	return &Drone{
		rng:       rng,
		anomalous: anomalous,
		home:      contracts.Location{Lat: 51.95 + rng.Float64()*0.8, Lon: 4.3 + rng.Float64()*1.2},
		battery:   40 + rng.Float64()*60,
		clock:     rng.Float64() * overheatEvery,
	}
}

// Location is where the drone is: its base.
func (d *Drone) Location() contracts.Location { return d.home }

// Telemetry advances the model to now and samples its sensors. The agent fills in Seq, TS and
// ReportingIntervalMS.
func (d *Drone) Telemetry(now time.Time) contracts.TelemetryFrame {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.last.IsZero() && now.After(d.last) {
		d.step(min(now.Sub(d.last), maxStep).Seconds())
	}
	if now.After(d.last) {
		d.last = now
	}

	f := contracts.TelemetryFrame{
		Lat: d.home.Lat, Lon: d.home.Lon,
		AltM: 120, OpStatus: contracts.OpInFlight,
		BatteryPct: math.Round(d.battery*10) / 10,
		SignalDBM:  -65 + d.rng.IntN(7) - 3,
	}
	switch {
	case d.charging:
		f.AltM, f.OpStatus = 0, contracts.OpCharging
	case d.returnLeft > 0:
		f.AltM, f.OpStatus = returnAltM, contracts.OpReturningToBase
	}
	f.MotorTempC = math.Round((d.motorTemp()+0.5*d.rng.NormFloat64())*10) / 10
	return f
}

// ReturnToBase starts a flight home of returnSecs, after which the drone charges. A drone that
// is already returning keeps going; one that is charging is already home, and that is an error.
func (d *Drone) ReturnToBase() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.charging {
		return errors.New("already at base, charging")
	}
	if d.returnLeft == 0 {
		d.returnLeft = returnSecs
	}
	return nil
}

// step advances the model by dt seconds.
func (d *Drone) step(dt float64) {
	d.clock = math.Mod(d.clock+dt, overheatEvery)
	switch {
	case d.charging:
		d.battery = min(100, d.battery+chargePerSec*dt)
		d.charging = d.battery < 100
	case d.returnLeft > 0:
		d.battery = max(0, d.battery-drainPerSec*dt)
		d.returnLeft = max(0, d.returnLeft-dt)
		d.charging = d.returnLeft == 0
	default:
		d.battery = max(0, d.battery-drainPerSec*dt)
		d.charging = d.battery <= returnAtPct
	}
}

// motorTemp follows the load. An anomalous drone's motor rises to overheatTempC and back during
// the first overheatSecs of every overheat cycle.
func (d *Drone) motorTemp() float64 {
	base := flightTempC
	if d.charging {
		base = groundTempC
	}
	if !d.anomalous || d.clock >= overheatSecs {
		return base
	}
	half := overheatSecs / 2
	return base + (overheatTempC-base)*(1-math.Abs(d.clock-half)/half)
}
