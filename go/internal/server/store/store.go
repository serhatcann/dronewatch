// Package store is the server's PostgreSQL access layer (§3.5).
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"dronewatch/internal/contracts"
	"dronewatch/internal/server/state"
)

type Store struct {
	pool *pgxpool.Pool
}

// Open creates a connection pool; it connects lazily, so call Ping to check the database.
func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func (s *Store) Close() { s.pool.Close() }

// IngestResult is what one ingest transaction did.
type IngestResult struct {
	BootID    string
	Response  contracts.IngestResponse
	NewLogs   []contracts.LogRecord      // rows actually inserted; duplicates are left out
	NewFrames []contracts.TelemetryFrame // likewise
	Drone     contracts.DroneView        // the drone after the transaction
}

// Ingest stores one batch in a single transaction: register the drone, insert its records
// (skipping ones already stored), copy the newest new frame into drone_state, and read the
// drone back. Phase 5 adds the §3.6 ordering rule; until then the batch's newest frame wins.
func (s *Store) Ingest(ctx context.Context, b *contracts.IngestBatch, receivedAt time.Time) (IngestResult, error) {
	res := IngestResult{BootID: b.BootID}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO drones (id, name) VALUES ($1, $1) ON CONFLICT (id) DO NOTHING`, b.DroneID)
		if err != nil {
			return fmt.Errorf("register drone: %w", err)
		}
		if res.NewLogs, res.NewFrames, err = insertRecords(ctx, tx, b, receivedAt); err != nil {
			return err
		}
		if err := upsertState(ctx, tx, b, newest(res.NewFrames), receivedAt); err != nil {
			return err
		}
		views, err := droneViews(ctx, tx, b.DroneID)
		if err != nil {
			return err
		}
		res.Drone = views[0]
		return nil
	})
	if err != nil {
		return IngestResult{}, fmt.Errorf("ingest %s: %w", b.DroneID, err)
	}
	res.Response.Telemetry = contracts.TelemetryCounts{Accepted: len(res.NewFrames), Duplicate: len(b.Telemetry) - len(res.NewFrames)}
	res.Response.Logs = contracts.LogCounts{Accepted: len(res.NewLogs), Duplicate: len(b.Logs) - len(res.NewLogs)}
	return res, nil
}

// ListDrones returns every drone, ordered by ID.
func (s *Store) ListDrones(ctx context.Context) ([]contracts.DroneView, error) {
	return droneViews(ctx, s.pool, "")
}

// insertRecords sends every insert in one round trip (a pgx.Batch). ON CONFLICT DO NOTHING
// skips records already stored, so a redelivered batch adds nothing; an insert that affected a
// row is a new record.
func insertRecords(ctx context.Context, tx pgx.Tx, b *contracts.IngestBatch, receivedAt time.Time) (
	[]contracts.LogRecord, []contracts.TelemetryFrame, error,
) {
	batch := &pgx.Batch{}
	for _, l := range b.Logs {
		level, _ := l.Level.Rank() // validated by the handler
		var lat, lon *float64
		if l.Location != nil {
			lat, lon = &l.Location.Lat, &l.Location.Lon
		}
		batch.Queue(`
			INSERT INTO logs (drone_id, boot_id, seq, ts, received_at, source, level, message,
			                  error_code, flow_id, kernel_seq, lat, lon, firmware_ver)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, ''), $11, $12, $13, $14)
			ON CONFLICT DO NOTHING`,
			b.DroneID, b.BootID, int64(l.Seq), l.TS, receivedAt, string(l.Source), level, l.Message,
			l.ErrorCode, l.FlowID, l.KernelSeq, lat, lon, l.FirmwareVer)
	}
	for _, f := range b.Telemetry {
		batch.Queue(`
			INSERT INTO telemetry (drone_id, boot_id, seq, ts, received_at, lat, lon, alt_m,
			                       battery_pct, signal_dbm, motor_temp_c, op_status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT DO NOTHING`,
			b.DroneID, b.BootID, int64(f.Seq), f.TS, receivedAt, f.Lat, f.Lon, f.AltM,
			f.BatteryPct, f.SignalDBM, f.MotorTempC, string(f.OpStatus))
	}

	results := tx.SendBatch(ctx, batch)
	defer func() { _ = results.Close() }()

	var logs []contracts.LogRecord
	for _, l := range b.Logs {
		tag, err := results.Exec()
		if err != nil {
			return nil, nil, fmt.Errorf("insert log: %w", err)
		}
		if tag.RowsAffected() == 1 {
			logs = append(logs, l)
		}
	}
	var frames []contracts.TelemetryFrame
	for _, f := range b.Telemetry {
		tag, err := results.Exec()
		if err != nil {
			return nil, nil, fmt.Errorf("insert telemetry: %w", err)
		}
		if tag.RowsAffected() == 1 {
			frames = append(frames, f)
		}
	}
	return logs, frames, nil
}

func newest(frames []contracts.TelemetryFrame) *contracts.TelemetryFrame {
	var n *contracts.TelemetryFrame
	for i := range frames {
		if n == nil || frames[i].Seq > n.Seq {
			n = &frames[i]
		}
	}
	return n
}

// upsertState marks the drone ONLINE and copies frame f into its current state. Without a new
// frame (a fully duplicate batch) there is nothing to change.
func upsertState(ctx context.Context, tx pgx.Tx, b *contracts.IngestBatch, f *contracts.TelemetryFrame, receivedAt time.Time) error {
	if f == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO drone_state AS s (drone_id, connectivity, op_status, last_boot_id, last_seq, last_ts,
		                              last_seen_at, lat, lon, alt_m, battery_pct, signal_dbm, motor_temp_c,
		                              reporting_interval_ms, version, updated_at)
		VALUES ($1, 'ONLINE', $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, 1, $6)
		ON CONFLICT (drone_id) DO UPDATE SET
			connectivity = 'ONLINE', op_status = EXCLUDED.op_status,
			last_boot_id = EXCLUDED.last_boot_id, last_seq = EXCLUDED.last_seq, last_ts = EXCLUDED.last_ts,
			last_seen_at = EXCLUDED.last_seen_at, lat = EXCLUDED.lat, lon = EXCLUDED.lon,
			alt_m = EXCLUDED.alt_m, battery_pct = EXCLUDED.battery_pct, signal_dbm = EXCLUDED.signal_dbm,
			motor_temp_c = EXCLUDED.motor_temp_c, reporting_interval_ms = EXCLUDED.reporting_interval_ms,
			version = s.version + 1, updated_at = EXCLUDED.updated_at`,
		b.DroneID, string(f.OpStatus), b.BootID, int64(f.Seq), f.TS, receivedAt,
		f.Lat, f.Lon, f.AltM, f.BatteryPct, f.SignalDBM, f.MotorTempC, f.ReportingIntervalMS)
	if err != nil {
		return fmt.Errorf("upsert drone_state: %w", err)
	}
	return nil
}

// querier is what pgxpool.Pool and pgx.Tx have in common.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// droneViews reads drones with their state and open-alert count; id "" means all drones.
func droneViews(ctx context.Context, q querier, id string) ([]contracts.DroneView, error) {
	rows, err := q.Query(ctx, `
		SELECT d.id, d.name, COALESCE(d.firmware_ver, ''), COALESCE(s.connectivity, 'OFFLINE'), s.op_status,
		       s.lat, s.lon, s.alt_m, s.battery_pct, s.signal_dbm, s.motor_temp_c, s.reporting_interval_ms,
		       s.last_seen_at, s.last_ts, COALESCE(s.version, 0),
		       (SELECT count(*) FROM alerts a WHERE a.drone_id = d.id AND a.status <> 'RESOLVED')
		FROM drones d
		LEFT JOIN drone_state s ON s.drone_id = d.id
		WHERE $1 = '' OR d.id = $1
		ORDER BY d.id`, id)
	if err != nil {
		return nil, fmt.Errorf("query drones: %w", err)
	}
	views, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.DroneView, error) {
		var v contracts.DroneView
		err := row.Scan(&v.ID, &v.Name, &v.FirmwareVer, &v.Connectivity, &v.OpStatus,
			&v.Lat, &v.Lon, &v.AltM, &v.BatteryPct, &v.SignalDBM, &v.MotorTempC, &v.ReportingIntervalMS,
			&v.LastSeenAt, &v.LastTS, &v.Version, &v.OpenAlerts)
		v.DisplayStatus = state.Display(v.Connectivity, v.OpenAlerts)
		return v, err
	})
	if err != nil {
		return nil, fmt.Errorf("scan drones: %w", err)
	}
	return views, nil
}
