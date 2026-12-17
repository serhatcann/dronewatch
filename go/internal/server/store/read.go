package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"dronewatch/internal/contracts"
)

// The read queries behind the UI's REST API (§3.3). Each one returns a bounded list.

// Drone returns one drone with its latest state and its open alerts, or ErrNotFound.
func (s *Store) Drone(ctx context.Context, id string) (contracts.DroneDetail, error) {
	views, err := droneViews(ctx, s.pool, []string{id})
	if err != nil {
		return contracts.DroneDetail{}, err
	}
	if len(views) == 0 {
		return contracts.DroneDetail{}, ErrNotFound
	}
	open := []contracts.AlertStatus{contracts.AlertActive, contracts.AlertAcknowledged}
	alerts, err := s.ListAlerts(ctx, id, open, maxOpenAlertsPerDrone)
	if err != nil {
		return contracts.DroneDetail{}, err
	}
	return contracts.DroneDetail{DroneView: views[0], Alerts: alerts}, nil
}

// maxOpenAlertsPerDrone is one per alert type; the partial unique index allows no more.
const maxOpenAlertsPerDrone = 16

// ListAlerts returns up to limit alerts, newest first, of one drone (or every drone when
// droneID is "") in any of statuses (or any status when statuses is empty).
func (s *Store) ListAlerts(ctx context.Context, droneID string, statuses []contracts.AlertStatus, limit int) ([]contracts.Alert, error) {
	var st []string // nil means NULL: no status filter
	for _, x := range statuses {
		st = append(st, string(x))
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+alertColumns+` FROM alerts
		WHERE ($1 = '' OR drone_id = $1) AND ($2::text[] IS NULL OR status = ANY($2))
		ORDER BY opened_at DESC
		LIMIT $3`, droneID, st, limit)
	if err != nil {
		return nil, fmt.Errorf("query alerts: %w", err)
	}
	alerts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.Alert, error) {
		return scanAlert(row)
	})
	if err != nil {
		return nil, fmt.Errorf("scan alerts: %w", err)
	}
	return alerts, nil
}

// ListCommands returns a drone's latest limit commands, newest first.
func (s *Store) ListCommands(ctx context.Context, droneID string, limit int) ([]contracts.Command, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+commandColumns+` FROM commands WHERE drone_id = $1
		ORDER BY created_at DESC
		LIMIT $2`, droneID, limit)
	if err != nil {
		return nil, fmt.Errorf("query commands: %w", err)
	}
	cmds, err := collectCommands(rows)
	if err != nil {
		return nil, fmt.Errorf("scan commands: %w", err)
	}
	return cmds, nil
}

// TelemetryHistory averages a drone's frames with device time in [from, to) into buckets of
// width bucket, aligned to from, oldest first. A bucket with no frames is left out. The caller
// sizes bucket so the number of buckets stays small.
func (s *Store) TelemetryHistory(ctx context.Context, droneID string, from, to time.Time, bucket time.Duration) ([]contracts.TelemetryPoint, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT date_bin($2::float8 * interval '1 second', ts, $3::timestamptz) AS bucket,
		       avg(battery_pct), avg(signal_dbm)::float8, avg(motor_temp_c), avg(alt_m)
		FROM telemetry
		WHERE drone_id = $1 AND ts >= $3::timestamptz AND ts < $4::timestamptz
		GROUP BY bucket
		ORDER BY bucket`, droneID, bucket.Seconds(), from, to)
	if err != nil {
		return nil, fmt.Errorf("query telemetry history: %w", err)
	}
	points, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.TelemetryPoint, error) {
		var p contracts.TelemetryPoint
		err := row.Scan(&p.TS, &p.BatteryPct, &p.SignalDBM, &p.MotorTempC, &p.AltM)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("scan telemetry history: %w", err)
	}
	return points, nil
}

// ListLogs returns up to limit log lines that pass f, newest first: the backlog the live log
// view starts from. The filter means what it means on the logs topic (§3.4); f must be valid.
func (s *Store) ListLogs(ctx context.Context, f contracts.LogFilter, limit int) ([]contracts.LogRecord, error) {
	minRank, _ := f.MinLevel.Rank() // "" ranks 0: every level
	rows, err := s.pool.Query(ctx, `
		SELECT drone_id, boot_id::text, seq, ts, source, level, message, error_code, flow_id, kernel_seq,
		       lat, lon, firmware_ver
		FROM logs
		WHERE ($1 = '' OR strpos(lower(drone_id), lower($1)) > 0) AND level >= $2 AND ($3 = '' OR source = $3)
		ORDER BY ts DESC
		LIMIT $4`, f.Drone, minRank, string(f.Source), limit)
	if err != nil {
		return nil, fmt.Errorf("query logs: %w", err)
	}
	logs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.LogRecord, error) {
		var (
			l         contracts.LogRecord
			seq       int64
			level     int16
			flowID    *string
			kernelSeq *int64
			lat, lon  *float64
			firmware  *string
		)
		err := row.Scan(&l.DroneID, &l.BootID, &seq, &l.TS, &l.Source, &level, &l.Message, &l.ErrorCode,
			&flowID, &kernelSeq, &lat, &lon, &firmware)
		l.Seq, l.Level = uint64(seq), contracts.LevelOfRank(level)
		if flowID != nil {
			l.FlowID = *flowID
		}
		if kernelSeq != nil {
			ks := uint32(*kernelSeq)
			l.KernelSeq = &ks
		}
		if lat != nil && lon != nil {
			l.Location = &contracts.Location{Lat: *lat, Lon: *lon}
		}
		if firmware != nil {
			l.FirmwareVer = *firmware
		}
		return l, err
	})
	if err != nil {
		return nil, fmt.Errorf("scan logs: %w", err)
	}
	return logs, nil
}
