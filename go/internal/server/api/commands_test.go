package api_test

// Integration tests for the command service: the real handlers, store and sweeper against a real
// PostgreSQL (see package testdb), with a fake clock. They run with the race detector in
// `make test-go`.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/server/api"
	"dronewatch/internal/server/commands"
	"dronewatch/internal/server/store"
	"dronewatch/internal/testdb"
)

const timeout = 30 * time.Second // DELIVER_TIMEOUT and EXEC_TIMEOUT

var t0 = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

// recorder is a Publisher that keeps what it is given.
type recorder struct {
	mu     sync.Mutex
	events []contracts.Event
}

func (r *recorder) Publish(events []contracts.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, events...)
}

// statuses returns the statuses of the command events published since the last call.
func (r *recorder) statuses() []contracts.CommandStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []contracts.CommandStatus
	for _, e := range r.events {
		if c, ok := e.Data.(contracts.Command); ok && e.Type == contracts.EventCommand {
			out = append(out, c.Status)
		}
	}
	r.events = nil
	return out
}

type env struct {
	t       *testing.T
	pool    *pgxpool.Pool
	clk     *clock.Fake
	pub     *recorder
	mux     *http.ServeMux
	sweeper *commands.Sweeper
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// newEnv starts an API on a fresh database holding drones drn-0001 and drn-0002. stopping is the
// API's Stopping channel, nil for a server that never stops.
func newEnv(t *testing.T, stopping <-chan struct{}) *env {
	t.Helper()
	url := testdb.New(t)
	ctx := context.Background()
	st, err := store.Open(ctx, url, 20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `INSERT INTO drones (id, name) VALUES ('drn-0001', 'drn-0001'), ('drn-0002', 'drn-0002')`); err != nil {
		t.Fatal(err)
	}

	e := &env{t: t, pool: pool, clk: clock.NewFake(t0), pub: &recorder{}, mux: http.NewServeMux()}
	(&api.API{
		Store: st, Pub: e.pub, Clock: e.clk, Log: quiet(),
		DeliverTimeout: timeout, ExecTimeout: timeout, Stopping: stopping,
	}).Register(e.mux)
	e.sweeper = &commands.Sweeper{Store: st, Pub: e.pub, Clock: e.clk, Log: quiet(), Interval: time.Second}
	return e
}

// do sends one request through the API and decodes a 2xx body into out, if out isn't nil.
func (e *env) do(method, path, body string, headers map[string]string, out any) int {
	req := httptest.NewRequestWithContext(context.Background(), method, path, bytes.NewReader([]byte(body)))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	if w.Code/100 == 2 && out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			e.t.Errorf("bad body %q: %v", w.Body, err) // not Fatal: some tests call this off the test goroutine
		}
	}
	return w.Code
}

func (e *env) create(drone, key, body string) (int, contracts.Command) {
	var c contracts.Command
	code := e.do(http.MethodPost, "/api/drones/"+drone+"/commands", body, map[string]string{"Idempotency-Key": key}, &c)
	return code, c
}

func (e *env) poll(drone, wait string) []contracts.AgentCommand {
	e.t.Helper()
	var list contracts.AgentCommandList
	if code := e.do(http.MethodGet, "/v1/agent/commands?drone_id="+drone+"&wait="+wait, "", nil, &list); code != http.StatusOK {
		e.t.Fatalf("poll got %d; want 200", code)
	}
	return list.Commands
}

func (e *env) ack(id string, status contracts.CommandStatus, errMsg string) (int, contracts.Command) {
	body, _ := json.Marshal(map[string]any{"status": status, "error": errMsg, "ts": e.clk.Now()})
	var c contracts.Command
	code := e.do(http.MethodPost, "/v1/agent/commands/"+id+"/ack", string(body), nil, &c)
	return code, c
}

func (e *env) commandRows() (n int) {
	e.t.Helper()
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM commands`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) sweep() int {
	e.t.Helper()
	n, err := e.sweeper.Sweep(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

const rtb = `{"type":"RETURN_TO_BASE"}`

// Phase 7's test: a repeated POST with the same Idempotency-Key, even many at once, creates one
// command and returns it every time.
func TestCreateIsIdempotentPerKey(t *testing.T) {
	e := newEnv(t, nil)

	code, first := e.create("drn-0001", "key-1", rtb)
	if code != http.StatusAccepted || first.Status != contracts.CommandPending || !first.ExpiresAt.Equal(t0.Add(timeout)) {
		t.Fatalf("create = %d %+v; want 202, PENDING, expiring at t0+30s", code, first)
	}
	if code, again := e.create("drn-0001", "key-1", rtb); code != http.StatusAccepted || again.ID != first.ID {
		t.Errorf("repeat = %d %s; want 202 and the same command %s", code, again.ID, first.ID)
	}

	ids := make(chan string, 10)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			_, c := e.create("drn-0001", "key-2", `{"type":"SET_REPORTING_INTERVAL","params":{"interval_s":5}}`)
			ids <- c.ID
		})
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Errorf("10 concurrent POSTs with one key returned %d commands; want 1", len(seen))
	}
	if n := e.commandRows(); n != 2 {
		t.Errorf("%d command rows; want 2, one per key", n)
	}
	if got := e.pub.statuses(); len(got) != 2 {
		t.Errorf("published %v; want one PENDING per new command", got)
	}

	if code, _ := e.create("drn-0404", "key-3", rtb); code != http.StatusNotFound {
		t.Errorf("unknown drone got %d; want 404", code)
	}
	if code, _ := e.create("drn-0001", "", rtb); code != http.StatusBadRequest {
		t.Errorf("no Idempotency-Key got %d; want 400", code)
	}
	if code, _ := e.create("drn-0001", "key-4", `{"type":"SET_REPORTING_INTERVAL"}`); code != http.StatusBadRequest {
		t.Errorf("missing params got %d; want 400", code)
	}
}

// A command's life through the agent endpoints (§3.6): it is delivered again until acknowledged,
// then DELIVERED, then COMPLETED. A repeated ack is a no-op, and an ack for another status after
// the end is a 409.
func TestCommandLifecycle(t *testing.T) {
	e := newEnv(t, nil)
	_, cmd := e.create("drn-0001", "k", rtb)

	// Not acknowledged yet, as when the poll response was lost: the next poll returns it again.
	for range 2 {
		if got := e.poll("drn-0001", "0s"); len(got) != 1 || got[0].ID != cmd.ID || string(got[0].Params) != `{}` {
			t.Fatalf("poll = %+v; want the PENDING command", got)
		}
	}
	if got := e.poll("drn-0002", "0s"); len(got) != 0 {
		t.Errorf("drn-0002's poll = %+v; want nothing", got)
	}

	e.clk.Advance(time.Second)
	code, c := e.ack(cmd.ID, contracts.CommandDelivered, "")
	if code != http.StatusOK || c.Status != contracts.CommandDelivered || !c.ExpiresAt.Equal(t0.Add(time.Second+timeout)) {
		t.Fatalf("ack DELIVERED = %d %+v; want 200, DELIVERED, a new deadline of ack time + 30s", code, c)
	}
	if got := e.poll("drn-0001", "0s"); len(got) != 0 {
		t.Errorf("poll after DELIVERED = %+v; want nothing", got)
	}
	if code, again := e.ack(cmd.ID, contracts.CommandDelivered, ""); code != http.StatusOK || again.Version != c.Version {
		t.Errorf("repeated DELIVERED = %d, version %d; want 200 and no change (version %d)", code, again.Version, c.Version)
	}
	if code, c = e.ack(cmd.ID, contracts.CommandCompleted, ""); code != http.StatusOK || c.Status != contracts.CommandCompleted || c.CompletedAt == nil {
		t.Fatalf("ack COMPLETED = %d %+v; want 200, COMPLETED", code, c)
	}
	if code, _ := e.ack(cmd.ID, contracts.CommandCompleted, ""); code != http.StatusOK {
		t.Errorf("repeated COMPLETED got %d; want 200", code)
	}
	for _, late := range []contracts.CommandStatus{contracts.CommandFailed, contracts.CommandDelivered} {
		if code, _ := e.ack(cmd.ID, late, ""); code != http.StatusConflict {
			t.Errorf("%s after COMPLETED got %d; want 409", late, code)
		}
	}
	if got, want := e.pub.statuses(), "[PENDING DELIVERED COMPLETED]"; fmt.Sprint(got) != want {
		t.Errorf("published %v; want %s, each change once", got, want)
	}

	// A result can arrive without its DELIVERED ack, and FAILED keeps the reason.
	_, cmd2 := e.create("drn-0001", "k2", rtb)
	if code, c := e.ack(cmd2.ID, contracts.CommandFailed, "already at base, charging"); code != http.StatusOK ||
		c.Status != contracts.CommandFailed || c.Error == nil || *c.Error != "already at base, charging" || c.DeliveredAt == nil {
		t.Errorf("FAILED from PENDING = %d %+v; want 200, FAILED with the reason", code, c)
	}

	if code, _ := e.ack("0193e0a4-0000-7000-8000-000000000404", contracts.CommandCompleted, ""); code != http.StatusNotFound {
		t.Errorf("ack of an unknown command got %d; want 404", code)
	}
	if code, _ := e.ack(cmd2.ID, contracts.CommandTimedOut, ""); code != http.StatusBadRequest {
		t.Errorf("an agent acking TIMED_OUT got %d; want 400", code)
	}
}

// A long-poll returns a command created while it waits, without waiting out its time, and the
// polls still open when the server stops answer at once.
func TestLongPoll(t *testing.T) {
	e := newEnv(t, nil)
	got := make(chan []contracts.AgentCommand, 1)
	start := time.Now()
	go func() { got <- e.poll("drn-0001", "20s") }()
	_, cmd := e.create("drn-0001", "k", rtb)
	select {
	case cmds := <-got:
		if len(cmds) != 1 || cmds[0].ID != cmd.ID {
			t.Errorf("poll = %+v; want the new command", cmds)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the poll didn't return the new command")
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("the poll took %v; want it to wake as soon as the command was created", waited)
	}

	stopping := make(chan struct{})
	close(stopping)
	stopped := newEnv(t, stopping)
	start = time.Now()
	if cmds := stopped.poll("drn-0001", "20s"); len(cmds) != 0 || time.Since(start) > 5*time.Second {
		t.Errorf("poll on a stopping server = %+v after %v; want an empty answer at once", cmds, time.Since(start))
	}
}

// Phase 7's sweeper and late-ack tests: each deadline (delivery, then result) ends its command
// TIMED_OUT, an expired command is no longer handed out, and an ack that arrives afterwards gets
// 409.
func TestSweeperTimesOutCommandsAndLateAcksGet409(t *testing.T) {
	e := newEnv(t, nil)
	_, never := e.create("drn-0001", "never", rtb) // never picked up: deadline t0+30s
	_, slow := e.create("drn-0001", "slow", rtb)   // delivered at t0+10s: result deadline t0+40s
	e.clk.Advance(10 * time.Second)
	if code, _ := e.ack(slow.ID, contracts.CommandDelivered, ""); code != http.StatusOK {
		t.Fatalf("ack DELIVERED got %d", code)
	}
	e.pub.statuses()

	e.clk.Advance(19 * time.Second) // t0+29s
	if n := e.sweep(); n != 0 {
		t.Errorf("sweep before any deadline timed out %d", n)
	}

	e.clk.Advance(2 * time.Second) // t0+31s
	if got := e.poll("drn-0001", "0s"); len(got) != 0 {
		t.Errorf("poll after the delivery deadline = %+v; want nothing", got)
	}
	if n := e.sweep(); n != 1 {
		t.Errorf("sweep at t0+31s timed out %d; want 1", n)
	}
	if code, _ := e.ack(never.ID, contracts.CommandCompleted, ""); code != http.StatusConflict {
		t.Errorf("late result for a timed-out command got %d; want 409", code)
	}

	e.clk.Advance(10 * time.Second) // t0+41s
	if n := e.sweep(); n != 1 {
		t.Errorf("sweep at t0+41s timed out %d; want 1", n)
	}
	if code, _ := e.ack(slow.ID, contracts.CommandCompleted, ""); code != http.StatusConflict {
		t.Errorf("late result for a timed-out command got %d; want 409", code)
	}
	if n := e.sweep(); n != 0 {
		t.Errorf("a third sweep timed out %d; want 0", n)
	}
	if got, want := fmt.Sprint(e.pub.statuses()), "[TIMED_OUT TIMED_OUT]"; got != want {
		t.Errorf("published %s; want %s", got, want)
	}

	var reasons []string
	rows, err := e.pool.Query(context.Background(), `SELECT error FROM commands WHERE status = 'TIMED_OUT' ORDER BY idempotency_key`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		reasons = append(reasons, r)
	}
	if want := "[not delivered before the deadline no result before the deadline]"; fmt.Sprint(reasons) != want {
		t.Errorf("reasons = %q; want %s", reasons, want)
	}
}
