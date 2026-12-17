package ingest_test

// Integration tests for the alerting engine: incidents opened and resolved by real ingests, and
// acknowledged through the real API handler, against a real PostgreSQL.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"dronewatch/internal/contracts"
	"dronewatch/internal/server/api"
)

// hot is frame seq with its motor at temp °C (the HIGH_MOTOR_TEMP rule: trigger 80, clear 75).
func hot(seq uint64, temp float64) contracts.TelemetryFrame {
	f := frame(seq, time.Duration(seq)*time.Second)
	f.MotorTempC = temp
	return f
}

// postTemp ingests one frame for drone.
func (e *env) postTemp(drone string, seq uint64, temp float64) {
	e.t.Helper()
	e.mustPost(batch(drone, bootA, []contracts.TelemetryFrame{hot(seq, temp)}))
}

// alertRow is what the tests check of a row of the alerts table.
type alertRow struct {
	id, status  string
	breaches    int
	ackedBy     *string
	version     int64
	hasResolved bool
}

// alertRows returns every alert of drone, oldest first.
func (e *env) alertRows(drone string) []alertRow {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), `
		SELECT id::text, status, breach_count, acknowledged_by, version, resolved_at IS NOT NULL
		FROM alerts WHERE drone_id = $1 ORDER BY opened_at`, drone)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []alertRow
	for rows.Next() {
		var r alertRow
		if err := rows.Scan(&r.id, &r.status, &r.breaches, &r.ackedBy, &r.version, &r.hasResolved); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// published returns the alerts and drone states published since the last take.
func (e *env) published() (alerts []contracts.Alert, drones []contracts.DroneView) {
	for _, ev := range e.pub.take() {
		switch d := ev.Data.(type) {
		case contracts.Alert:
			alerts = append(alerts, d)
		case contracts.DroneView:
			drones = append(drones, d)
		}
	}
	return alerts, drones
}

// ack sends POST /api/alerts/{id}/ack through the real API handler.
func (e *env) ack(id, operator string) (int, contracts.Alert) {
	e.t.Helper()
	mux := http.NewServeMux()
	(&api.API{Store: e.store, Pub: e.pub, Clock: e.clk, Log: quiet()}).Register(mux)
	body, _ := json.Marshal(contracts.AckAlertRequest{Operator: operator})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/alerts/"+id+"/ack", bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	var a contracts.Alert
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			e.t.Errorf("bad ack body %q: %v", w.Body, err) // not Fatal: the race test calls this off the test goroutine
		}
	}
	return w.Code, a
}

func TestAlertOpensAndResolvesWithOneRowPerIncident(t *testing.T) {
	e := newEnv(t, 4)
	const id = "drn-0002"

	e.postTemp(id, 1, 92)
	rows := e.alertRows(id)
	if len(rows) != 1 || rows[0].status != "ACTIVE" {
		t.Fatalf("after a breach: %+v; want one ACTIVE alert", rows)
	}
	alerts, drones := e.published()
	if len(alerts) != 1 || alerts[0].Status != contracts.AlertActive || alerts[0].ID != rows[0].id {
		t.Errorf("published alerts %+v; want the new ACTIVE alert", alerts)
	}
	if len(drones) != 1 || drones[0].OpenAlerts != 1 || drones[0].DisplayStatus != contracts.StatusWarning {
		t.Errorf("published drone states %+v; want one with 1 open alert, WARNING", drones)
	}

	// The same batch again (a lost response): it is a duplicate and drives no transition.
	e.postTemp(id, 1, 92)
	if rows := e.alertRows(id); len(rows) != 1 || rows[0].breaches != 1 {
		t.Errorf("after a duplicate batch: %+v; want the same alert, 1 breach", rows)
	}
	e.postTemp(id, 2, 95) // still beyond the trigger: the same incident
	e.postTemp(id, 3, 78) // in the band: no change, no event
	if alerts, _ := e.published(); len(alerts) != 1 {
		t.Errorf("published %d alert events for a breach and an in-band frame; want 1, for the breach", len(alerts))
	}

	e.postTemp(id, 4, 70) // recovered
	rows = e.alertRows(id)
	if len(rows) != 1 || rows[0].status != "RESOLVED" || rows[0].breaches != 2 || !rows[0].hasResolved {
		t.Errorf("after recovery: %+v; want one RESOLVED alert with 2 breaches", rows)
	}
	alerts, drones = e.published()
	if len(alerts) != 1 || alerts[0].Status != contracts.AlertResolved ||
		len(drones) != 1 || drones[0].OpenAlerts != 0 || drones[0].DisplayStatus != contracts.StatusNominal {
		t.Errorf("published %+v and %+v; want the RESOLVED alert and the drone back to NOMINAL", alerts, drones)
	}

	e.postTemp(id, 5, 88) // a new breach: a new incident
	if rows := e.alertRows(id); len(rows) != 2 || rows[0].status != "RESOLVED" || rows[1].status != "ACTIVE" {
		t.Errorf("after a second breach: %+v; want the old incident RESOLVED and a new one ACTIVE", rows)
	}
	if d := e.drone(id); d.OpenAlerts != 1 {
		t.Errorf("open alerts = %d; want 1", d.OpenAlerts)
	}
}

func TestAcknowledgeAlert(t *testing.T) {
	e := newEnv(t, 4)
	const drone = "drn-0002"
	e.postTemp(drone, 1, 92)
	id := e.alertRows(drone)[0].id
	e.pub.take()

	code, a := e.ack(id, "alice")
	if code != http.StatusOK || a.Status != contracts.AlertAcknowledged || a.AcknowledgedBy == nil || *a.AcknowledgedBy != "alice" ||
		a.AcknowledgedAt == nil || !a.AcknowledgedAt.Equal(t0) || a.Version != 1 {
		t.Fatalf("ack: %d %+v; want 200, ACKNOWLEDGED by alice at the server's time, version 1", code, a)
	}
	if alerts, drones := e.published(); len(alerts) != 1 || len(drones) != 0 {
		t.Errorf("ack published %d alerts and %d drone states; want 1 and 0", len(alerts), len(drones))
	}

	// Idempotent: a second ack succeeds, keeps the first operator, and publishes nothing.
	if code, again := e.ack(id, "bob"); code != http.StatusOK || *again.AcknowledgedBy != "alice" || again.Version != 1 {
		t.Errorf("second ack: %d %+v; want 200, still alice, version 1", code, again)
	}
	if events := e.pub.take(); len(events) != 0 {
		t.Errorf("a repeated ack published %d events; want none", len(events))
	}

	// A continued breach updates the incident but can't undo the acknowledgement.
	e.postTemp(drone, 2, 95)
	if r := e.alertRows(drone)[0]; r.status != "ACKNOWLEDGED" || r.breaches != 2 {
		t.Errorf("after another breach: %+v; want ACKNOWLEDGED, 2 breaches", r)
	}

	e.postTemp(drone, 3, 70)
	if r := e.alertRows(drone)[0]; r.status != "RESOLVED" || r.ackedBy == nil {
		t.Errorf("after recovery: %+v; want RESOLVED, still acknowledged by alice", r)
	}
	if code, _ := e.ack(id, "alice"); code != http.StatusConflict {
		t.Errorf("ack of a resolved alert: %d; want 409", code)
	}

	for _, c := range []struct {
		id, operator string
		want         int
	}{
		{"0193e0a4-0000-7000-8000-0000000000ff", "alice", http.StatusNotFound},
		{"not-a-uuid", "alice", http.StatusNotFound},
		{id, "   ", http.StatusBadRequest},
	} {
		if code, _ := e.ack(c.id, c.operator); code != c.want {
			t.Errorf("ack %q by %q: %d; want %d", c.id, c.operator, code, c.want)
		}
	}
}

// An operator acknowledges an alert while the drone's next batch resolves it. A blocking
// transaction holds the alert's row lock so that both contenders queue behind it, in the order
// the case chooses; then it lets go. Whichever goes first, the second sees its result: the
// alert ends RESOLVED, and an acknowledgement either came first and is kept, or came second and
// gets 409. No write is lost, and the versions follow the commit order.
func TestAcknowledgementRacesResolution(t *testing.T) {
	e := newEnv(t, 4)
	ctx := context.Background()
	for i, ackFirst := range []bool{true, false} {
		drone := fmt.Sprintf("drn-%04d", i+1)
		e.postTemp(drone, 1, 92)
		id := e.alertRows(drone)[0].id
		e.pub.take()

		blocker, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := blocker.Exec(ctx, `SELECT 1 FROM alerts WHERE id = $1 FOR UPDATE`, id); err != nil {
			t.Fatal(err)
		}
		ackCode, ingestCode := make(chan int, 1), make(chan int, 1)
		ack := func() { go func() { code, _ := e.ack(id, "alice"); ackCode <- code }() }
		resolve := func() {
			go func() { ingestCode <- e.post(batch(drone, bootA, []contracts.TelemetryFrame{hot(2, 70)})).code }()
		}
		if ackFirst {
			ack()
			e.waitForLockWaiters(1)
			resolve()
		} else {
			resolve()
			e.waitForLockWaiters(1)
			ack()
		}
		e.waitForLockWaiters(2)
		if err := blocker.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		gotAck, gotIngest := <-ackCode, <-ingestCode

		rows := e.alertRows(drone)
		if gotIngest != http.StatusOK || len(rows) != 1 || rows[0].status != "RESOLVED" {
			t.Fatalf("ack first %v: ingest %d, rows %+v; want 200 and one RESOLVED alert", ackFirst, gotIngest, rows)
		}
		r := rows[0]
		// version: 0 when inserted, +1 for the acknowledgement, +1 for the resolution.
		if ackFirst && (gotAck != http.StatusOK || r.ackedBy == nil || r.version != 2) {
			t.Errorf("ack first: ack %d, row %+v; want 200, the row acknowledged and resolved, version 2", gotAck, r)
		}
		if !ackFirst && (gotAck != http.StatusConflict || r.ackedBy != nil || r.version != 1) {
			t.Errorf("resolution first: ack %d, row %+v; want 409, the row resolved only, version 1", gotAck, r)
		}
		// One event per write (a 409 writes nothing), and the newest carries the final version,
		// so a client that keeps the highest version ends up with the row as stored.
		alerts, _ := e.published()
		newest := int64(-1)
		for _, a := range alerts {
			newest = max(newest, a.Version)
		}
		if len(alerts) != int(r.version) || newest != r.version {
			t.Errorf("ack first %v: published %+v; want %d events, the newest at version %d", ackFirst, alerts, r.version, r.version)
		}
	}
}

// waitForLockWaiters polls until n sessions of the test database are waiting for a lock.
func (e *env) waitForLockWaiters(n int) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		err := e.pool.QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
		if err != nil {
			e.t.Fatal(err)
		}
		if waiting == n {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("%d sessions waiting for a lock; want %d", waiting, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
