// Package store is the server's PostgreSQL access layer.
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"dronewatch/internal/contracts"
	"dronewatch/internal/server/alerts"
	"dronewatch/internal/server/state"
)

type Store struct {
	pool *pgxpool.Pool
}

// Open creates a connection pool of at most maxConns connections; it connects lazily, so call
// Ping to check the database.
func Open(ctx context.Context, url string, maxConns int32) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = maxConns
	// Without it, a request that needs a new connection while the database is unreachable waits
	// for the operating system's TCP timeout, minutes long: /readyz and the UI's reads would hang
	// instead of failing.
	cfg.ConnConfig.ConnectTimeout = 3 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func (s *Store) Close() { s.pool.Close() }

// IngestResult is what one ingest transaction did.
type IngestResult struct {
	Response contracts.IngestResponse
	NewLogs  []contracts.LogRecord // rows actually inserted; duplicates are left out
	Alerts   []contracts.Alert     // incidents the batch opened, extended or resolved, as written
	// Drone is the drone's state after the transaction, or nil if the batch changed nothing a
	// client can see (a duplicate or stale batch from a drone that was already ONLINE).
	Drone *contracts.DroneView
}

// Ingest stores one batch in a single transaction:
//
//  0. register the drone if it is new and record its firmware, then lock its drone_state row and
//     its open alerts. Concurrent batches for one drone queue up on this lock and apply one after
//     another; other drones don't wait.
//  1. insert the logs, skipping those already stored (the idempotency key is the primary key);
//  2. insert the telemetry the same way, which yields the frames that are new;
//  3. run state.Apply on the new frames: only a frame newer than the state may change it. Then
//     run the applied frames through the alert rules;
//  4. write drone_state: the drone is ONLINE and was seen at receivedAt. Then write the alerts.
//
// The caller publishes the result after the commit, so a rolled-back batch is never announced.
func (s *Store) Ingest(ctx context.Context, b *contracts.IngestBatch, rules []alerts.Rule, receivedAt time.Time) (IngestResult, error) {
	var res IngestResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := lockDrone(ctx, tx, b.DroneID, firmwareOf(b))
		if err != nil {
			return err
		}
		newLogs, newFrames, err := insertRecords(ctx, tx, b, receivedAt)
		if err != nil {
			return err
		}
		applied := state.Apply(cur.last, b.BootID, newFrames)
		changes := alerts.Evaluate(b.DroneID, rules, cur.openAlerts, applied.Applied)
		// An alert changes only on an applied frame, which already bumps the drone's version, so
		// the drone_state event below carries the new open-alert count and display status.
		changed := len(applied.Applied) > 0 || cur.connectivity != contracts.Online
		if err := writeState(ctx, tx, b, applied, changed, receivedAt); err != nil {
			return err
		}
		if res.Alerts, err = writeAlerts(ctx, tx, changes, receivedAt); err != nil {
			return err
		}
		if changed {
			views, err := droneViews(ctx, tx, []string{b.DroneID})
			if err != nil {
				return err
			}
			res.Drone = &views[0]
		}
		res.NewLogs = newLogs
		res.Response = contracts.IngestResponse{
			Telemetry: contracts.TelemetryCounts{
				Accepted: len(applied.Applied), Stale: applied.Stale, Duplicate: len(b.Telemetry) - len(newFrames),
			},
			Logs: contracts.LogCounts{Accepted: len(newLogs), Duplicate: len(b.Logs) - len(newLogs)},
		}
		return nil
	})
	if err != nil {
		return IngestResult{}, fmt.Errorf("ingest %s: %w", b.DroneID, err)
	}
	return res, nil
}

// firmwareOf is the firmware version the batch's logs report, or "" when it has none. The agent
// stamps the same version on every record it sends.
func firmwareOf(b *contracts.IngestBatch) string {
	if len(b.Logs) == 0 {
		return ""
	}
	return b.Logs[0].FirmwareVer
}

// lockedDrone is a drone's state as read under its row lock.
type lockedDrone struct {
	connectivity contracts.Connectivity
	last         *state.Last       // nil until the drone has had a frame applied
	openAlerts   []contracts.Alert // ACTIVE and ACKNOWLEDGED, at most one per type
}

// lockDrone registers the drone if it is new and records the firmware its logs report, then
// locks its drone_state row and its open alerts until the transaction ends. A new drone starts
// OFFLINE with no frames, so its first batch flips it ONLINE like any other reconnect. The five
// statements share one round trip.
//
// Locking the open alerts serialises this batch with an operator's acknowledgement of one of
// them (Store.AckAlert): whichever comes second sees the other's result. Locks are always
// taken in this order, drone_state first, and the acknowledgement locks only its alert row, so
// the two can't deadlock.
func lockDrone(ctx context.Context, tx pgx.Tx, id, firmware string) (lockedDrone, error) {
	batch := &pgx.Batch{}
	batch.Queue(`INSERT INTO drones (id, name) VALUES ($1, $1) ON CONFLICT (id) DO NOTHING`, id)
	// Writes only when the version changed, so a steady drone costs an index lookup, not a write.
	batch.Queue(`UPDATE drones SET firmware_ver = $2 WHERE id = $1 AND $2 <> '' AND firmware_ver IS DISTINCT FROM $2`, id, firmware)
	batch.Queue(`INSERT INTO drone_state (drone_id, connectivity) VALUES ($1, 'OFFLINE') ON CONFLICT (drone_id) DO NOTHING`, id)
	batch.Queue(`SELECT connectivity, last_boot_id::text, last_seq, last_ts FROM drone_state WHERE drone_id = $1 FOR UPDATE`, id)
	batch.Queue(`SELECT `+alertColumns+` FROM alerts WHERE drone_id = $1 AND status <> 'RESOLVED' FOR UPDATE`, id)
	results := tx.SendBatch(ctx, batch)
	defer func() { _ = results.Close() }()

	for range 3 {
		if _, err := results.Exec(); err != nil {
			return lockedDrone{}, fmt.Errorf("register drone: %w", err)
		}
	}
	var (
		d    lockedDrone
		boot *string
		seq  *int64
		ts   *time.Time
	)
	if err := results.QueryRow().Scan(&d.connectivity, &boot, &seq, &ts); err != nil {
		return lockedDrone{}, fmt.Errorf("lock drone state: %w", err)
	}
	if boot != nil && seq != nil && ts != nil { // written together, so all three are set or none
		d.last = &state.Last{BootID: *boot, Seq: uint64(*seq), TS: *ts}
	}
	rows, err := results.Query()
	if err != nil {
		return lockedDrone{}, fmt.Errorf("lock open alerts: %w", err)
	}
	if d.openAlerts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.Alert, error) {
		return scanAlert(row)
	}); err != nil {
		return lockedDrone{}, fmt.Errorf("lock open alerts: %w", err)
	}
	return d, nil
}

// writeState marks the drone ONLINE and seen at receivedAt. When a frame was applied it also
// copies the newest one into the state. version goes up only if something a client can see
// changed (a new state, or OFFLINE → ONLINE); a duplicate batch just refreshes last_seen_at.
func writeState(ctx context.Context, tx pgx.Tx, b *contracts.IngestBatch, r state.Result, changed bool, receivedAt time.Time) error {
	bump := 0
	if changed {
		bump = 1
	}
	f := r.Newest()
	if f == nil {
		_, err := tx.Exec(ctx, `
			UPDATE drone_state SET connectivity = 'ONLINE', last_seen_at = $2, updated_at = $2, version = version + $3
			WHERE drone_id = $1`, b.DroneID, receivedAt, bump)
		if err != nil {
			return fmt.Errorf("update drone_state: %w", err)
		}
		return nil
	}
	_, err := tx.Exec(ctx, `
		UPDATE drone_state SET connectivity = 'ONLINE', last_seen_at = $2, updated_at = $2, version = version + $3,
			op_status = $4, last_boot_id = $5, last_seq = $6, last_ts = $7,
			lat = $8, lon = $9, alt_m = $10, battery_pct = $11, signal_dbm = $12, motor_temp_c = $13,
			reporting_interval_ms = $14
		WHERE drone_id = $1`,
		b.DroneID, receivedAt, bump,
		string(f.OpStatus), b.BootID, int64(f.Seq), f.TS,
		f.Lat, f.Lon, f.AltM, f.BatteryPct, f.SignalDBM, f.MotorTempC, f.ReportingIntervalMS)
	if err != nil {
		return fmt.Errorf("update drone_state: %w", err)
	}
	return nil
}

// MarkOffline flips to OFFLINE every ONLINE drone that has been silent for longer than
// max(offlineAfter, 3 × its reporting interval) and returns them. Silence is counted from
// the later of the drone's last ingest and watchingSince, so after a server or database outage no
// drone is declared dead before it has had a full window to report. The predicate is evaluated under the
// row lock: an ingest that is refreshing last_seen_at wins, and the drone stays ONLINE.
func (s *Store) MarkOffline(ctx context.Context, now, watchingSince time.Time, offlineAfter time.Duration) ([]contracts.DroneView, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE drone_state SET connectivity = 'OFFLINE', version = version + 1, updated_at = $1::timestamptz
		WHERE connectivity = 'ONLINE'
		  AND GREATEST(last_seen_at, $2::timestamptz) < $1::timestamptz - GREATEST(
		        $3::float8 * interval '1 second',
		        3 * COALESCE(reporting_interval_ms, 0) * interval '1 millisecond')
		RETURNING drone_id`, now, watchingSince, offlineAfter.Seconds())
	if err != nil {
		return nil, fmt.Errorf("mark offline: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("mark offline: %w", err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return droneViews(ctx, s.pool, ids)
}

// ListDrones returns every drone, ordered by ID.
func (s *Store) ListDrones(ctx context.Context) ([]contracts.DroneView, error) {
	return droneViews(ctx, s.pool, nil)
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

// querier is what pgxpool.Pool and pgx.Tx have in common.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// droneViews reads drones with their state and open-alert count; nil ids means all drones.
func droneViews(ctx context.Context, q querier, ids []string) ([]contracts.DroneView, error) {
	rows, err := q.Query(ctx, `
		SELECT d.id, d.name, COALESCE(d.firmware_ver, ''), COALESCE(s.connectivity, 'OFFLINE'), s.op_status,
		       s.lat, s.lon, s.alt_m, s.battery_pct, s.signal_dbm, s.motor_temp_c, s.reporting_interval_ms,
		       s.last_seen_at, s.last_ts, COALESCE(s.version, 0),
		       (SELECT count(*) FROM alerts a WHERE a.drone_id = d.id AND a.status <> 'RESOLVED')
		FROM drones d
		LEFT JOIN drone_state s ON s.drone_id = d.id
		WHERE $1::text[] IS NULL OR d.id = ANY($1)
		ORDER BY d.id`, ids)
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
