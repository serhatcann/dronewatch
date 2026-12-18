// Package contracts holds the wire types of the ingest, command, REST and WebSocket APIs,
// shared by the simulator, the server and (mirrored in web/lib/contracts.ts) the web app. Change
// both sides together.
package contracts

// Level is a log severity: DEBUG < INFO < WARN < ERROR < CRITICAL.
type Level string

const (
	LevelDebug    Level = "DEBUG"
	LevelInfo     Level = "INFO"
	LevelWarn     Level = "WARN"
	LevelError    Level = "ERROR"
	LevelCritical Level = "CRITICAL"
)

var levels = [...]Level{LevelDebug, LevelInfo, LevelWarn, LevelError, LevelCritical}

// Rank is the level's position (DEBUG 0 … CRITICAL 4), stored in logs.level.
func (l Level) Rank() (int16, bool) {
	for i, v := range levels {
		if v == l {
			return int16(i), true
		}
	}
	return 0, false
}

// LevelOfRank is the level at rank r, the inverse of Rank; DEBUG for a rank out of range.
func LevelOfRank(r int16) Level {
	if r < 0 || int(r) >= len(levels) {
		return LevelDebug
	}
	return levels[r]
}

// Source says where a log line came from.
type Source string

const (
	SourceKernel Source = "kernel"
	SourceAgent  Source = "agent"
)

func (s Source) Valid() bool { return s == SourceKernel || s == SourceAgent }

// OpStatus is a drone's operational status as it reports it.
type OpStatus string

const (
	OpIdle            OpStatus = "IDLE"
	OpInFlight        OpStatus = "IN_FLIGHT"
	OpReturningToBase OpStatus = "RETURNING_TO_BASE"
	OpLanded          OpStatus = "LANDED"
	OpCharging        OpStatus = "CHARGING"
	OpFault           OpStatus = "FAULT"
)

func (s OpStatus) Valid() bool {
	switch s {
	case OpIdle, OpInFlight, OpReturningToBase, OpLanded, OpCharging, OpFault:
		return true
	}
	return false
}

// Connectivity is whether the server considers a drone to be reporting.
type Connectivity string

const (
	Online  Connectivity = "ONLINE"
	Offline Connectivity = "OFFLINE"
)

// DisplayStatus is the one status the UI shows for a drone.
type DisplayStatus string

const (
	StatusNominal DisplayStatus = "NOMINAL"
	StatusWarning DisplayStatus = "WARNING"
	StatusOffline DisplayStatus = "OFFLINE"
)

// AlertType is what an alert rule watches.
type AlertType string

const (
	AlertLowBattery    AlertType = "LOW_BATTERY"
	AlertHighMotorTemp AlertType = "HIGH_MOTOR_TEMP"
	AlertWeakSignal    AlertType = "WEAK_SIGNAL"
)

// AlertStatus is where an incident is in its lifecycle. ACTIVE and ACKNOWLEDGED are open.
type AlertStatus string

const (
	AlertActive       AlertStatus = "ACTIVE"
	AlertAcknowledged AlertStatus = "ACKNOWLEDGED"
	AlertResolved     AlertStatus = "RESOLVED"
)
