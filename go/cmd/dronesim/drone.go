package main

import (
	"time"

	"dronewatch/internal/contracts"
)

const (
	reportInterval = 2 * time.Second
	kernelRate     = 1.0 // synthetic kernel events per second
	firmwareVer    = "1.4.2"
)

// constEnv is what a drone reports until Phase 5's flight model arrives: it sits at its home
// base with constant sensor readings. It implements agent.Env and is safe for concurrent use
// because it never changes.
type constEnv struct {
	home contracts.Location
}

func (e constEnv) Location() contracts.Location { return e.home }

func (e constEnv) Telemetry(time.Time) contracts.TelemetryFrame {
	return contracts.TelemetryFrame{
		Lat: e.home.Lat, Lon: e.home.Lon, AltM: 120,
		BatteryPct: 80, SignalDBM: -65, MotorTempC: 45, OpStatus: contracts.OpInFlight,
	}
}
