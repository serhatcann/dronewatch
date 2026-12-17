package contracts

import "time"

// DroneView is a drone as the UI sees it: an element of GET /api/drones and the data of a
// drone_state event. State fields are null until the drone's first frame.
type DroneView struct {
	ID                  string        `json:"id"`
	Name                string        `json:"name"`
	FirmwareVer         string        `json:"firmware_ver"`
	Connectivity        Connectivity  `json:"connectivity"`
	DisplayStatus       DisplayStatus `json:"display_status"`
	OpStatus            *OpStatus     `json:"op_status"`
	Lat                 *float64      `json:"lat"`
	Lon                 *float64      `json:"lon"`
	AltM                *float64      `json:"alt_m"`
	BatteryPct          *float64      `json:"battery_pct"`
	SignalDBM           *int          `json:"signal_dbm"`
	MotorTempC          *float64      `json:"motor_temp_c"`
	ReportingIntervalMS *int          `json:"reporting_interval_ms"`
	LastSeenAt          *time.Time    `json:"last_seen_at"` // server receive time
	LastTS              *time.Time    `json:"last_ts"`      // device time of the newest frame
	OpenAlerts          int           `json:"open_alerts"`
	Version             int64         `json:"version"` // clients keep the highest
}

// DroneDetail is the body of GET /api/drones/{id}: the drone with its latest telemetry, and its
// open alerts.
type DroneDetail struct {
	DroneView
	Alerts []Alert `json:"alerts"` // ACTIVE and ACKNOWLEDGED, newest first
}

// TelemetryPoint is one time bucket of GET /api/drones/{id}/telemetry: the averages of the
// frames whose device time falls in [ts, ts + bucket).
type TelemetryPoint struct {
	TS         time.Time `json:"ts"`
	BatteryPct float64   `json:"battery_pct"`
	SignalDBM  float64   `json:"signal_dbm"`
	MotorTempC float64   `json:"motor_temp_c"`
	AltM       float64   `json:"alt_m"`
}

// Alert is one incident: a row of the alerts table (§3.5), the data of an alert event, and the
// body of POST /api/alerts/{id}/ack. opened_at, last_breach_at and resolved_at are the device
// times of the frames that caused them; acknowledged_at and updated_at are server times.
type Alert struct {
	ID             string      `json:"id"`
	DroneID        string      `json:"drone_id"`
	Type           AlertType   `json:"type"`
	Status         AlertStatus `json:"status"`
	OpenedAt       time.Time   `json:"opened_at"`
	LastBreachAt   time.Time   `json:"last_breach_at"`
	BreachCount    int         `json:"breach_count"` // frames beyond the trigger threshold
	Threshold      float64     `json:"threshold"`    // the trigger threshold
	TriggerValue   float64     `json:"trigger_value"`
	LastValue      float64     `json:"last_value"`
	PeakValue      float64     `json:"peak_value"` // the worst value seen
	AcknowledgedAt *time.Time  `json:"acknowledged_at"`
	AcknowledgedBy *string     `json:"acknowledged_by"`
	ResolvedAt     *time.Time  `json:"resolved_at"`
	Version        int64       `json:"version"` // clients keep the highest
	UpdatedAt      time.Time   `json:"updated_at"`
}

// AckAlertRequest is the body of POST /api/alerts/{id}/ack.
type AckAlertRequest struct {
	Operator string `json:"operator"`
}
