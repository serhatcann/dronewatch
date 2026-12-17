package api_test

// Integration tests for the read endpoints of §3.3, against a real PostgreSQL. Rows are inserted
// directly: what is under test is the queries, not the ingest path that writes them.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"dronewatch/internal/contracts"
)

const bootA = "0193e0a4-0000-7000-8000-00000000000a"

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) get(path string, out any) int {
	e.t.Helper()
	return e.do(http.MethodGet, path, "", nil, out)
}

func rfc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// History is averaged into date_bin buckets aligned to from, and the bucket widens so that a
// long range still comes back as at most 500 points.
func TestTelemetryHistory(t *testing.T) {
	e := newEnv(t, nil)
	// drn-0001: a frame every 2 s for the 30 minutes before t0, motor temperature = frame number.
	e.exec(`INSERT INTO telemetry (drone_id, boot_id, seq, ts, received_at, lat, lon, alt_m, battery_pct, signal_dbm, motor_temp_c, op_status)
		SELECT 'drn-0001', $1, g, $2::timestamptz + g * interval '2 seconds', now(), 52, 4, 100, 80, -60, g, 'IN_FLIGHT'
		FROM generate_series(0, 899) g`, bootA, t0.Add(-30*time.Minute))
	// drn-0002: a frame a minute for a day.
	day := t0.Add(-48 * time.Hour)
	e.exec(`INSERT INTO telemetry (drone_id, boot_id, seq, ts, received_at, lat, lon, alt_m, battery_pct, signal_dbm, motor_temp_c, op_status)
		SELECT 'drn-0002', $1, g, $2::timestamptz + g * interval '1 minute', now(), 52, 4, 100, 80, -60, 40, 'IN_FLIGHT'
		FROM generate_series(0, 1439) g`, bootA, day)

	var points []contracts.TelemetryPoint
	path := fmt.Sprintf("/api/drones/drn-0001/telemetry?from=%s&to=%s&bucket=10s", rfc(t0.Add(-30*time.Minute)), rfc(t0))
	if code := e.get(path, &points); code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, code)
	}
	// 30 minutes of 10 s buckets, 5 frames each: the first averages frames 0–4.
	if len(points) != 180 || !points[0].TS.Equal(t0.Add(-30*time.Minute)) || points[0].MotorTempC != 2 || points[1].MotorTempC != 7 {
		t.Fatalf("got %d points, first %+v; want 180 from t0-30m, averaging 5 frames each", len(points), points[0])
	}

	// No from or to: the last hour before now, which holds the same 30 minutes.
	if code := e.get("/api/drones/drn-0001/telemetry", &points); code != http.StatusOK || len(points) != 180 {
		t.Errorf("default range: %d, %d points; want 200 and 180", code, len(points))
	}

	// A day in 10 s buckets would be 8,640 points: the bucket widens to keep it to 500.
	path = fmt.Sprintf("/api/drones/drn-0002/telemetry?from=%s&to=%s&bucket=10s", rfc(day), rfc(day.Add(24*time.Hour)))
	if code := e.get(path, &points); code != http.StatusOK || len(points) == 0 || len(points) > 500 {
		t.Fatalf("a day of history: %d, %d points; want 200 and at most 500", code, len(points))
	}
	if step := points[1].TS.Sub(points[0].TS); step < 172*time.Second {
		t.Errorf("bucket = %v; want it widened to at least a day / 500", step)
	}

	for _, bad := range []string{"?from=yesterday", "?bucket=10ms", "?from=" + rfc(t0) + "&to=" + rfc(t0.Add(-time.Hour)),
		"?from=" + rfc(t0.Add(-8*24*time.Hour)) + "&to=" + rfc(t0)} {
		if code := e.get("/api/drones/drn-0001/telemetry"+bad, nil); code != http.StatusBadRequest {
			t.Errorf("telemetry%s = %d; want 400", bad, code)
		}
	}
}

func (e *env) insertAlert(drone, typ, status string, opened time.Time) {
	e.t.Helper()
	e.exec(`INSERT INTO alerts (drone_id, type, status, opened_at, last_breach_at, threshold, trigger_value, last_value, peak_value)
		VALUES ($1, $2, $3, $4, $4, 80, 90, 90, 90)`, drone, typ, status, opened)
}

func alertKeys(alerts []contracts.Alert) string {
	var out []string
	for _, a := range alerts {
		out = append(out, fmt.Sprintf("%s/%s/%s", a.DroneID, a.Type, a.Status))
	}
	return strings.Join(out, " ")
}

func TestDroneDetailAndAlertFeed(t *testing.T) {
	e := newEnv(t, nil)
	e.insertAlert("drn-0001", "HIGH_MOTOR_TEMP", "RESOLVED", t0.Add(-3*time.Hour))
	e.insertAlert("drn-0001", "HIGH_MOTOR_TEMP", "ACTIVE", t0.Add(-1*time.Hour))
	e.insertAlert("drn-0001", "LOW_BATTERY", "ACKNOWLEDGED", t0.Add(-2*time.Hour))
	e.insertAlert("drn-0002", "WEAK_SIGNAL", "ACTIVE", t0.Add(-30*time.Minute))

	var d contracts.DroneDetail
	if code := e.get("/api/drones/drn-0001", &d); code != http.StatusOK || d.ID != "drn-0001" {
		t.Fatalf("GET /api/drones/drn-0001 = %d %+v", code, d)
	}
	if got := alertKeys(d.Alerts); got != "drn-0001/HIGH_MOTOR_TEMP/ACTIVE drn-0001/LOW_BATTERY/ACKNOWLEDGED" {
		t.Errorf("open alerts = %s; want the ACTIVE and ACKNOWLEDGED ones, newest first", got)
	}
	if code := e.get("/api/drones/drn-0404", nil); code != http.StatusNotFound {
		t.Errorf("unknown drone = %d; want 404", code)
	}

	tests := []struct{ query, want string }{
		{"", "drn-0002/WEAK_SIGNAL/ACTIVE drn-0001/HIGH_MOTOR_TEMP/ACTIVE drn-0001/LOW_BATTERY/ACKNOWLEDGED drn-0001/HIGH_MOTOR_TEMP/RESOLVED"},
		{"?status=ACTIVE,ACKNOWLEDGED", "drn-0002/WEAK_SIGNAL/ACTIVE drn-0001/HIGH_MOTOR_TEMP/ACTIVE drn-0001/LOW_BATTERY/ACKNOWLEDGED"},
		{"?status=RESOLVED&drone_id=drn-0001", "drn-0001/HIGH_MOTOR_TEMP/RESOLVED"},
		{"?drone_id=drn-0003", ""},
	}
	for _, tt := range tests {
		var alerts []contracts.Alert
		if code := e.get("/api/alerts"+tt.query, &alerts); code != http.StatusOK || alerts == nil || alertKeys(alerts) != tt.want {
			t.Errorf("GET /api/alerts%s = %d [%s]; want [%s]", tt.query, code, alertKeys(alerts), tt.want)
		}
	}
	if code := e.get("/api/alerts?status=OPEN", nil); code != http.StatusBadRequest {
		t.Errorf("unknown status = %d; want 400", code)
	}
}

func TestCommandHistory(t *testing.T) {
	e := newEnv(t, nil)
	for i := range 3 {
		e.create("drn-0001", fmt.Sprint("k", i), rtb)
		e.clk.Advance(time.Second)
	}
	var cmds []contracts.Command
	if code := e.get("/api/drones/drn-0001/commands?limit=2", &cmds); code != http.StatusOK || len(cmds) != 2 ||
		!cmds[0].CreatedAt.After(cmds[1].CreatedAt) {
		t.Errorf("GET commands?limit=2 = %d, %d commands; want the newest 2, newest first", code, len(cmds))
	}
	if code := e.get("/api/drones/drn-0002/commands", &cmds); code != http.StatusOK || cmds == nil || len(cmds) != 0 {
		t.Errorf("a drone with no commands = %d %v; want 200 []", code, cmds)
	}
	if code := e.get("/api/drones/drn-0001/commands?limit=500", nil); code != http.StatusBadRequest {
		t.Errorf("limit=500 = %d; want 400", code)
	}
}

// The log backlog filters like the logs topic (§3.4) and returns the newest lines first.
func TestLogBacklog(t *testing.T) {
	e := newEnv(t, nil)
	lines := []struct {
		drone, source string
		level         int
		age           time.Duration
		msg           string
	}{
		{"drn-0042", "kernel", 2, 1 * time.Second, "a"}, // WARN
		{"drn-0042", "agent", 3, 2 * time.Second, "b"},  // ERROR
		{"drn-0001", "kernel", 4, 3 * time.Second, "c"}, // CRITICAL
		{"drn-0042", "kernel", 0, 4 * time.Second, "d"}, // DEBUG
	}
	for i, l := range lines {
		e.exec(`INSERT INTO logs (drone_id, boot_id, seq, ts, received_at, source, level, message, error_code, flow_id, kernel_seq, lat, lon, firmware_ver)
			VALUES ($1, $2, $3, $4, now(), $5, $6, $7, -5, 'a1b2', 99, 52.3, 4.8, '1.4.2')`,
			l.drone, bootA, i+1, t0.Add(-l.age), l.source, l.level, l.msg)
	}

	tests := []struct{ query, want string }{
		{"", "a b c d"},
		{"?drone=0042&min_level=WARN&source=kernel", "a"},
		{"?drone=DRN-00", "a b c d"},
		{"?min_level=ERROR", "b c"},
		{"?source=agent", "b"},
		{"?limit=2", "a b"},
	}
	for _, tt := range tests {
		var logs []contracts.LogRecord
		code := e.get("/api/logs"+tt.query, &logs)
		var got []string
		for _, l := range logs {
			got = append(got, l.Message)
		}
		if code != http.StatusOK || strings.Join(got, " ") != tt.want {
			t.Errorf("GET /api/logs%s = %d %v; want [%s]", tt.query, code, got, tt.want)
		}
	}

	var logs []contracts.LogRecord
	e.get("/api/logs?limit=1", &logs)
	l := logs[0]
	if l.Level != contracts.LevelWarn || l.BootID != bootA || l.KernelSeq == nil || *l.KernelSeq != 99 ||
		l.Location == nil || l.Location.Lat != 52.3 || l.FlowID != "a1b2" || l.FirmwareVer != "1.4.2" {
		t.Errorf("log record = %+v; want every stored field back, level as its name", l)
	}
	for _, bad := range []string{"?min_level=LOUD", "?source=radio", "?limit=0", "?limit=5000"} {
		if code := e.get("/api/logs"+bad, nil); code != http.StatusBadRequest {
			t.Errorf("GET /api/logs%s = %d; want 400", bad, code)
		}
	}
}
