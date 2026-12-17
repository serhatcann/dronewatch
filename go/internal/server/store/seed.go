package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"dronewatch/internal/contracts"
	"dronewatch/internal/server/alerts"
)

// The demo data that `server seed` loads (PLAN.md Phase 9).
const (
	// SeedBootID is the boot_id of every seeded frame. Agents number their runs with fresh
	// UUIDv7s, so live data can never share it, and every live frame comes from another run.
	SeedBootID = "00000000-0000-7000-8000-00005eed0000"

	seedFrames = 360 // per drone: six hours at one frame a minute

	// OfflineFirst … OfflineFirst+OfflineCount-1 (drn-9001 … drn-9020) exist only in the seed. They
	// are never simulated (dronesim stops at drn-9000) and were last seen hours ago, so they stay
	// OFFLINE. Five of them were overheating when they went silent and keep an open alert.
	OfflineFirst = 9001
	OfflineCount = 20

	// seedMarker marks a seeded database. The seed commits in one transaction and only the seed
	// creates this drone, so its row means the seed has run.
	seedMarker = "drn-9001"
)

// SeedResult is what Seed loaded; Skipped means the database was already seeded.
type SeedResult struct {
	Skipped  bool
	Drones   int64
	Frames   int64
	Alerts   int
	Commands int
}

// Seed loads the demo data, in one transaction, unless the database is already seeded:
//
//   - the registry: the simulated drones drn-0001 … drn-<simDrones> and the offline ones;
//   - six hours of telemetry per drone, one frame a minute, ending at now for the simulated
//     drones and two to five hours earlier for the offline ones. Battery, signal and altitude
//     follow sine waves with noise, and every hundredth simulated drone (drn-0007, drn-0107, …)
//     overheats three times;
//   - each drone's state from its newest frame. Every drone starts OFFLINE: the simulated ones
//     come ONLINE with their first live batch, whose frames are newer (§3.6 Ordering);
//   - the alerts that history produces, found by running each drone's frames through the alert
//     rules exactly as ingest does, so the alert history always matches the charts. Two of the
//     five open alerts are then acknowledged;
//   - a handful of finished commands.
//
// The noise comes from PostgreSQL's random() with a fixed seed, so every run loads the same data
// relative to now.
func (s *Store) Seed(ctx context.Context, now time.Time, simDrones int, rules []alerts.Rule) (SeedResult, error) {
	if simDrones < 1 || simDrones >= OfflineFirst {
		return SeedResult{}, fmt.Errorf("seed: the simulated fleet must be 1 to %d drones, got %d", OfflineFirst-1, simDrones)
	}
	var res SeedResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var seeded bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM drones WHERE id = $1)`, seedMarker).Scan(&seeded); err != nil {
			return fmt.Errorf("check seed marker: %w", err)
		}
		if seeded {
			res.Skipped = true
			return nil
		}
		var err error
		if res.Drones, res.Frames, err = seedFleet(ctx, tx, now, simDrones); err != nil {
			return err
		}
		if res.Alerts, err = seedAlerts(ctx, tx, rules); err != nil {
			return err
		}
		res.Commands, err = seedCommands(ctx, tx, now)
		return err
	})
	if err != nil {
		return SeedResult{}, fmt.Errorf("seed: %w", err)
	}
	return res, nil
}

// seedFleet writes the drones, their telemetry history and their state.
func seedFleet(ctx context.Context, tx pgx.Tx, now time.Time, simDrones int) (drones, frames int64, err error) {
	if _, err := tx.Exec(ctx, `SELECT setseed(0.42)`); err != nil {
		return 0, 0, fmt.Errorf("seed random: %w", err)
	}
	// One row per drone with what its history is generated from: when its last frame is, a
	// phase so the fleet doesn't move in step, a home base around Amsterdam, and, for drones that
	// overheat, how many minutes before the last frame the latest episode peaks (hot_at). Their
	// episodes peak hot_at, hot_at+120 and hot_at+240 minutes before the last frame. The
	// simulated drones' episodes are all over at least half an hour before now; the offline
	// drones were at the peak of one when they went silent.
	tag, err := tx.Exec(ctx, `
		CREATE TEMP TABLE seed_fleet ON COMMIT DROP AS
		SELECT format('drn-%s', lpad(n::text, 4, '0')) AS id,
		       CASE WHEN n >= $3 THEN $1::timestamptz - interval '2 hours' - (n - $3) * interval '10 minutes'
		            ELSE $1::timestamptz END AS last_ts,
		       CASE WHEN n % 100 = 7 AND n < $3 THEN 45 + n % 30
		            WHEN n BETWEEN $3 AND $3 + 4 THEN 0 END AS hot_at,
		       random() * 2 * pi() AS phase,
		       51.95 + random() * 0.8 AS home_lat,
		       4.3 + random() * 1.2 AS home_lon
		FROM (SELECT generate_series(1, $2::int) UNION ALL SELECT generate_series($3::int, $3::int + $4::int - 1)) AS fleet (n)`,
		now, simDrones, OfflineFirst, OfflineCount)
	if err != nil {
		return 0, 0, fmt.Errorf("plan seed fleet: %w", err)
	}
	drones = tag.RowsAffected()

	// ON CONFLICT: a database that already holds live drones keeps their rows and their state.
	if _, err := tx.Exec(ctx, `
		INSERT INTO drones (id, name, firmware_ver, home_lat, home_lon)
		SELECT id, id, CASE WHEN last_ts < $1 THEN '1.3.9' ELSE '1.4.2' END, home_lat, home_lon FROM seed_fleet
		ON CONFLICT (id) DO NOTHING`, now); err != nil {
		return 0, 0, fmt.Errorf("seed drones: %w", err)
	}

	// Minute m runs from 0 (the oldest frame) to seedFrames-1 (the newest). The battery swings
	// between about 32 and 92 % over two hours and the drone charges while it rises, on the ground
	// and with a cool motor. An overheating episode lasts about 30 minutes: heat climbs from 0 to 1
	// and back, pulling the motor temperature from its base towards 95 °C.
	tag, err = tx.Exec(ctx, `
		INSERT INTO telemetry (drone_id, boot_id, seq, ts, received_at, lat, lon, alt_m,
		                       battery_pct, signal_dbm, motor_temp_c, op_status)
		SELECT id, $1, m + 1, ts, ts, home_lat, home_lon,
		       CASE WHEN charging THEN 0 ELSE round((110 + 20 * random())::numeric, 1) END,
		       round((62 + 30 * sin(x) + random() - 0.5)::numeric, 1),
		       round(-67 + 6 * sin(3 * x) + 4 * random() - 2),
		       round(((CASE WHEN charging THEN 30 ELSE 50 END) * (1 - heat) + 95 * heat + random() - 0.5)::numeric, 1),
		       CASE WHEN charging THEN 'CHARGING' ELSE 'IN_FLIGHT' END
		FROM (
			SELECT f.id, f.home_lat, f.home_lon, m,
			       f.last_ts - ($2 - 1 - m) * interval '1 minute' AS ts,
			       2 * pi() * m / 120 + f.phase AS x,
			       cos(2 * pi() * m / 120 + f.phase) > 0 AS charging,
			       CASE WHEN f.hot_at IS NULL THEN 0
			            ELSE greatest(0, 1 - least(abs($2 - 1 - m - f.hot_at), abs($2 - 1 - m - f.hot_at - 120),
			                                       abs($2 - 1 - m - f.hot_at - 240)) / 15.0) END AS heat
			FROM seed_fleet f, generate_series(0, $2::int - 1) AS m
		) AS frame`, SeedBootID, seedFrames)
	if err != nil {
		return 0, 0, fmt.Errorf("seed telemetry: %w", err)
	}
	frames = tag.RowsAffected()

	// Each drone's state is its newest frame. A seeded frame stands for a minute of flight, hence
	// the 60 s reporting interval; the first live frame replaces it.
	if _, err := tx.Exec(ctx, `
		INSERT INTO drone_state (drone_id, connectivity, op_status, last_boot_id, last_seq, last_ts, last_seen_at,
		                         lat, lon, alt_m, battery_pct, signal_dbm, motor_temp_c, reporting_interval_ms,
		                         version, updated_at)
		SELECT DISTINCT ON (t.drone_id) t.drone_id, 'OFFLINE', t.op_status, t.boot_id, t.seq, t.ts, t.received_at,
		       t.lat, t.lon, t.alt_m, t.battery_pct, t.signal_dbm, t.motor_temp_c, 60000, 1, t.ts
		FROM telemetry t JOIN seed_fleet f ON f.id = t.drone_id
		WHERE t.boot_id = $1
		ORDER BY t.drone_id, t.seq DESC
		ON CONFLICT (drone_id) DO NOTHING`, SeedBootID); err != nil {
		return 0, 0, fmt.Errorf("seed drone state: %w", err)
	}
	return drones, frames, nil
}

// seedAlerts runs every seeded drone's history through the alert rules, as one batch of frames
// in sequence order, and stores the incidents it produces just as ingest does. Then it
// acknowledges two of the five open alerts, so the feed shows both open statuses.
func seedAlerts(ctx context.Context, tx pgx.Tx, rules []alerts.Rule) (int, error) {
	type drone struct {
		changes []alerts.Change
		lastTS  time.Time
	}
	var (
		found  []drone
		id     string
		frames = make([]contracts.TelemetryFrame, 0, seedFrames) // one drone's history at a time
	)
	flush := func() {
		if len(frames) == 0 {
			return
		}
		if c := alerts.Evaluate(id, rules, nil, frames); len(c) > 0 {
			found = append(found, drone{changes: c, lastTS: frames[len(frames)-1].TS})
		}
		frames = frames[:0]
	}

	rows, err := tx.Query(ctx, `
		SELECT drone_id, ts, battery_pct, signal_dbm, motor_temp_c FROM telemetry
		WHERE boot_id = $1 ORDER BY drone_id, seq`, SeedBootID)
	if err != nil {
		return 0, fmt.Errorf("read seeded telemetry: %w", err)
	}
	for rows.Next() {
		var (
			droneID string
			f       contracts.TelemetryFrame
		)
		if err := rows.Scan(&droneID, &f.TS, &f.BatteryPct, &f.SignalDBM, &f.MotorTempC); err != nil {
			rows.Close()
			return 0, fmt.Errorf("read seeded telemetry: %w", err)
		}
		if droneID != id {
			flush()
			id = droneID
		}
		frames = append(frames, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("read seeded telemetry: %w", err)
	}
	flush()

	n := 0
	for _, d := range found {
		// The server would have received the frames as they were sent, so the rows were last
		// written at the drone's newest frame.
		written, err := writeAlerts(ctx, tx, d.changes, d.lastTS)
		if err != nil {
			return 0, err
		}
		n += len(written)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE alerts SET status = 'ACKNOWLEDGED', acknowledged_at = opened_at + interval '3 minutes',
			acknowledged_by = 'seed', version = version + 1, updated_at = opened_at + interval '3 minutes'
		WHERE status = 'ACTIVE' AND drone_id = ANY($1)`, []string{"drn-9002", "drn-9004"}); err != nil {
		return 0, fmt.Errorf("acknowledge seeded alerts: %w", err)
	}
	return n, nil
}

// seedCommand is one finished command of the seeded history.
type seedCommand struct {
	drone  string
	typ    contracts.CommandType
	params string
	status contracts.CommandStatus
	err    string
	ago    time.Duration // created this long before now
}

// seedCommands writes a few finished commands, one of each final status at least. A delivered
// command was acknowledged a second after it was created and finished a second later.
func seedCommands(ctx context.Context, tx pgx.Tx, now time.Time) (int, error) {
	cmds := []seedCommand{
		{"drn-0001", contracts.CommandReturnToBase, `{}`, contracts.CommandCompleted, "", 5 * time.Hour},
		{"drn-0001", contracts.CommandSetReportingInterval, `{"interval_s": 5}`, contracts.CommandCompleted, "", 4 * time.Hour},
		{"drn-0001", contracts.CommandSetReportingInterval, `{"interval_s": 2}`, contracts.CommandCompleted, "", 3*time.Hour + 30*time.Minute},
		{"drn-0001", contracts.CommandSetReportingInterval, `{"interval_s": 90}`, contracts.CommandFailed, "interval_s must be 1 to 60, got 90", 3 * time.Hour},
		{"drn-0001", contracts.CommandReturnToBase, `{}`, contracts.CommandFailed, "already at base, charging", 90 * time.Minute},
		// drn-9001 went silent two hours ago, so a command sent after that never got through.
		{"drn-9001", contracts.CommandReturnToBase, `{}`, contracts.CommandTimedOut, "not delivered before the deadline", 100 * time.Minute},
	}
	const deadline = 30 * time.Second // the default DELIVER_TIMEOUT and EXEC_TIMEOUT (§3.6)

	batch := &pgx.Batch{}
	for i, c := range cmds {
		created := now.Add(-c.ago)
		var delivered, completed *time.Time
		expires, version, updated := created.Add(deadline), 1, created.Add(deadline)
		if c.status != contracts.CommandTimedOut {
			d, f := created.Add(time.Second), created.Add(2*time.Second)
			delivered, completed = &d, &f
			expires, version, updated = d.Add(deadline), 2, f
		}
		var errText *string
		if c.err != "" {
			errText = &c.err
		}
		batch.Queue(`
			INSERT INTO commands (drone_id, type, params, status, idempotency_key, created_at, delivered_at,
			                      completed_at, expires_at, error, version, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			c.drone, string(c.typ), c.params, string(c.status), fmt.Sprintf("seed-%d", i+1), created, delivered,
			completed, expires, errText, version, updated)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return 0, fmt.Errorf("seed commands: %w", err)
	}
	return len(cmds), nil
}
