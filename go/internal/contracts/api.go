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
