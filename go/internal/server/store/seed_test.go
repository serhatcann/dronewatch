package store_test

// Integration test for the demo data (PLAN.md Phase 9), against a real PostgreSQL.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"dronewatch/internal/contracts"
	"dronewatch/internal/server/alerts"
	"dronewatch/internal/server/store"
	"dronewatch/internal/testdb"
)

// rules are the §3.6 defaults.
var rules = []alerts.Rule{
	{Type: contracts.AlertLowBattery, Trigger: 20, Clear: 25},
	{Type: contracts.AlertHighMotorTemp, Trigger: 80, Clear: 75},
	{Type: contracts.AlertWeakSignal, Trigger: -90, Clear: -85},
}

var now = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

// The seed loads the registry, six hours of history per drone, the alerts that history
// produces and a few commands; a second run changes nothing; and live data applies on top.
// 110 simulated drones include two that overheat, drn-0007 and drn-0107.
func TestSeed(t *testing.T) {
	ctx := context.Background()
	url := testdb.New(t)
	st, err := store.Open(ctx, url, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	res, err := st.Seed(ctx, now, 110, rules)
	if err != nil {
		t.Fatal(err)
	}
	// Each overheating drone has three episodes: 2 simulated + 5 offline drones.
	want := store.SeedResult{Drones: 130, Frames: 130 * 360, Alerts: 7 * 3, Commands: 6}
	if res != want {
		t.Fatalf("seed = %+v; want %+v", res, want)
	}

	t.Run("registry and state", func(t *testing.T) {
		drones, err := st.ListDrones(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(drones) != 130 {
			t.Fatalf("%d drones; want 130", len(drones))
		}
		for _, d := range drones {
			// Nobody has reported yet: the simulated drones come ONLINE with their first batch.
			if d.Connectivity != contracts.Offline || d.LastTS == nil || d.LastSeenAt == nil {
				t.Fatalf("%s: %+v; want OFFLINE with a newest frame", d.ID, d)
			}
			offline := d.ID >= "drn-9001"
			if !offline && !d.LastTS.Equal(now) {
				t.Errorf("%s: history ends at %v; want now", d.ID, d.LastTS)
			}
			if offline && (d.LastSeenAt.After(now.Add(-2*time.Hour)) || d.LastSeenAt.Before(now.Add(-6*time.Hour))) {
				t.Errorf("%s: last seen %v; want two to six hours ago", d.ID, d.LastSeenAt)
			}
		}
	})

	t.Run("alerts match the overheating episodes", func(t *testing.T) {
		list, err := st.ListAlerts(ctx, "", nil, 500)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]int{} // "drone status" → incidents
		for _, a := range list {
			if a.Type != contracts.AlertHighMotorTemp {
				t.Errorf("%s: a %s alert; the seeded battery and signal stay in bounds", a.DroneID, a.Type)
			}
			if a.Status == contracts.AlertResolved && (a.ResolvedAt == nil || !a.ResolvedAt.After(a.OpenedAt) || a.PeakValue <= 80) {
				t.Errorf("resolved alert %+v; want a peak above 80 and a resolution after the opening", a)
			}
			got[fmt.Sprintf("%s %s", a.DroneID, a.Status)]++
		}
		want := map[string]int{"drn-0007 RESOLVED": 3, "drn-0107 RESOLVED": 3}
		for n := 9001; n <= 9005; n++ {
			// Each offline drone went silent mid-episode, which leaves that incident open.
			open := contracts.AlertActive
			if n%2 == 0 {
				open = contracts.AlertAcknowledged
			}
			want[fmt.Sprintf("drn-%d RESOLVED", n)] = 2
			want[fmt.Sprintf("drn-%d %s", n, open)] = 1
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("alerts by drone and status:\n got %v\nwant %v", got, want)
		}
	})

	t.Run("commands", func(t *testing.T) {
		statuses := map[contracts.CommandStatus]bool{}
		for _, id := range []string{"drn-0001", "drn-9001"} {
			cmds, err := st.ListCommands(ctx, id, 20)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range cmds {
				statuses[c.Status] = true
			}
		}
		for _, s := range []contracts.CommandStatus{contracts.CommandCompleted, contracts.CommandFailed, contracts.CommandTimedOut} {
			if !statuses[s] {
				t.Errorf("no seeded %s command", s)
			}
		}
	})

	t.Run("a second run skips", func(t *testing.T) {
		again, err := st.Seed(ctx, now.Add(time.Hour), 110, rules)
		if err != nil {
			t.Fatal(err)
		}
		var frames int64
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM telemetry`).Scan(&frames); err != nil {
			t.Fatal(err)
		}
		if !again.Skipped || frames != want.Frames {
			t.Errorf("second seed = %+v with %d frames stored; want skipped and %d", again, frames, want.Frames)
		}
	})

	t.Run("live data applies on top", func(t *testing.T) {
		// A new agent run's first frame is newer than the seeded state: another boot_id, later ts.
		b := &contracts.IngestBatch{
			DroneID: "drn-0001", BootID: "0193e0a4-0000-7000-8000-00000000000a", SentAt: now.Add(3 * time.Second),
			Telemetry: []contracts.TelemetryFrame{{
				Seq: 1, TS: now.Add(2 * time.Second), Lat: 52, Lon: 4.9, AltM: 120, BatteryPct: 80,
				SignalDBM: -65, MotorTempC: 50, OpStatus: contracts.OpInFlight, ReportingIntervalMS: 2000,
			}},
		}
		r, err := st.Ingest(ctx, b, rules, now.Add(3*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if r.Response.Telemetry.Accepted != 1 || r.Drone == nil || r.Drone.Connectivity != contracts.Online ||
			*r.Drone.BatteryPct != 80 {
			t.Errorf("first live batch: %+v, drone %+v; want the frame applied and the drone ONLINE", r.Response, r.Drone)
		}
	})

	t.Run("fleet size is checked", func(t *testing.T) {
		for _, n := range []int{0, 9001} {
			if _, err := st.Seed(ctx, now, n, rules); err == nil {
				t.Errorf("Seed with %d simulated drones succeeded; want an error", n)
			}
		}
	})
}
