package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dronewatch/internal/agent/shipper"
	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
)

// commandServer is the server side of the command protocol (§3.2), reduced to one command: polls
// return it while it is PENDING, and acks set its status.
type commandServer struct {
	*httptest.Server

	mu         sync.Mutex
	cmd        contracts.AgentCommand
	status     contracts.CommandStatus
	deliveries int                    // polls that returned the command
	acks       []contracts.CommandAck // every ack that arrived, applied or not
	ackCode    int                    // if set, every ack gets this status and changes nothing
	// loseAcks makes acks fail with 503 until the command has been delivered twice: the
	// server never hears them, so the command stays PENDING and is delivered again.
	loseAcks bool
}

func newCommandServer(t *testing.T, cmd contracts.AgentCommand) *commandServer {
	t.Helper()
	s := &commandServer{cmd: cmd, status: contracts.CommandPending}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agent/commands", s.poll)
	mux.HandleFunc("POST /v1/agent/commands/{id}/ack", s.ack)
	mux.HandleFunc("POST /v1/ingest", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *commandServer) poll(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("drone_id") != testDrone || r.URL.Query().Get("wait") != "25s" {
		http.Error(w, "bad poll "+r.URL.RawQuery, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	pending := s.status == contracts.CommandPending
	if pending {
		s.deliveries++
	}
	s.mu.Unlock()
	if !pending { // nothing new: hold the poll until the agent gives up on it
		<-r.Context().Done()
		return
	}
	_ = json.NewEncoder(w).Encode(contracts.AgentCommandList{Commands: []contracts.AgentCommand{s.cmd}})
}

func (s *commandServer) ack(w http.ResponseWriter, r *http.Request) {
	var ack contracts.CommandAck
	if r.PathValue("id") != s.cmd.ID || json.NewDecoder(r.Body).Decode(&ack) != nil {
		http.Error(w, "bad ack", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acks = append(s.acks, ack)
	switch {
	case s.ackCode != 0:
		w.WriteHeader(s.ackCode)
	case s.loseAcks && s.deliveries < 2:
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		s.status = ack.Status
	}
}

func (s *commandServer) state() (status contracts.CommandStatus, deliveries int, acks []contracts.CommandAck) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, s.deliveries, append([]contracts.CommandAck(nil), s.acks...)
}

// droneEnv is fakeEnv with a ReturnToBase that counts its calls and returns err.
type droneEnv struct {
	fakeEnv
	err   error
	calls atomic.Int32
}

func (e *droneEnv) ReturnToBase() error {
	e.calls.Add(1)
	return e.err
}

func newCommandAgent(srv *commandServer, env Env) *Agent {
	return New(Config{
		DroneID: testDrone, BootID: testBoot, FirmwareVer: "1.4.2",
		Shipper: shipper.Config{
			URL: srv.URL + "/v1/ingest", Client: srv.Client(),
			BackoffBase: time.Millisecond, BackoffMax: 5 * time.Millisecond,
		},
		CommandsURL: srv.URL + "/v1/agent/commands",
	}, &scriptedSource{}, env, clock.NewFake(t0), nil)
}

func command(id string, typ contracts.CommandType, params string) contracts.AgentCommand {
	return contracts.AgentCommand{ID: id, Type: typ, Params: json.RawMessage(params), CreatedAt: t0, ExpiresAt: t0.Add(30 * time.Second)}
}

// Every command is acknowledged as DELIVERED, then with its result; a drone that can't carry it
// out reports FAILED with the reason.
func TestCommandsAreAcknowledgedThenReportTheirResult(t *testing.T) {
	tests := []struct {
		name      string
		cmd       contracts.AgentCommand
		rtbErr    error
		want      contracts.CommandStatus
		wantError string // a substring of the FAILED reason
	}{
		{"return to base", command("c1", contracts.CommandReturnToBase, `{}`), nil, contracts.CommandCompleted, ""},
		{"return to base while charging", command("c2", contracts.CommandReturnToBase, `{}`),
			errors.New("already at base, charging"), contracts.CommandFailed, "charging"},
		{"interval of 5 s", command("c3", contracts.CommandSetReportingInterval, `{"interval_s":5}`), nil, contracts.CommandCompleted, ""},
		{"interval of 0 s", command("c4", contracts.CommandSetReportingInterval, `{"interval_s":0}`), nil, contracts.CommandFailed, "1 to 60"},
		{"interval of 61 s", command("c5", contracts.CommandSetReportingInterval, `{"interval_s":61}`), nil, contracts.CommandFailed, "1 to 60"},
		{"interval missing", command("c6", contracts.CommandSetReportingInterval, `{}`), nil, contracts.CommandFailed, "interval_s"},
		{"unknown type", command("c7", "SELF_DESTRUCT", `{}`), nil, contracts.CommandFailed, "unknown command type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newCommandServer(t, tt.cmd)
			a := newCommandAgent(srv, &droneEnv{err: tt.rtbErr})
			a.handleCommand(t.Context(), tt.cmd)

			_, _, acks := srv.state()
			if len(acks) != 2 || acks[0].Status != contracts.CommandDelivered || acks[1].Status != tt.want {
				t.Fatalf("acks = %+v; want DELIVERED, then %s", acks, tt.want)
			}
			gotErr := ""
			if acks[1].Error != nil {
				gotErr = *acks[1].Error
			}
			if tt.wantError == "" && gotErr != "" || !strings.Contains(gotErr, tt.wantError) {
				t.Errorf("error = %q; want it to mention %q", gotErr, tt.wantError)
			}
		})
	}
}

// An ack is retried while the server can't take it, and not at all once the server says the
// command has already ended (409).
func TestAckRetriesUntilAcceptedAndStopsOnConflict(t *testing.T) {
	tests := []struct {
		code     int
		wantAcks int // DELIVERED and the result, with their retries
	}{
		{http.StatusOK, 2},
		{http.StatusConflict, 2},
		{http.StatusServiceUnavailable, 2 * ackAttempts},
		{http.StatusBadRequest, 2},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.code), func(t *testing.T) {
			cmd := command("c1", contracts.CommandReturnToBase, `{}`)
			srv := newCommandServer(t, cmd)
			srv.ackCode = tt.code
			env := &droneEnv{}
			newCommandAgent(srv, env).handleCommand(t.Context(), cmd)

			if _, _, acks := srv.state(); len(acks) != tt.wantAcks {
				t.Errorf("server got %d acks; want %d", len(acks), tt.wantAcks)
			}
			if env.calls.Load() != 1 {
				t.Errorf("executed %d times; want once whatever the acks do", env.calls.Load())
			}
		})
	}
}

// Phase 7's test: the server never hears the DELIVERED ack (nor the result), so the command stays
// PENDING and the next poll delivers it again. The agent recognises it, reports its result
// again, and doesn't execute it a second time.
func TestRedeliveredCommandIsExecutedOnce(t *testing.T) {
	cmd := command("0193e0a4-0000-7000-8000-0000000000c1", contracts.CommandReturnToBase, `{}`)
	srv := newCommandServer(t, cmd)
	srv.loseAcks = true
	env := &droneEnv{}
	a := newCommandAgent(srv, env)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	eventually(t, "the command to complete", func() bool {
		status, _, _ := srv.state()
		return status == contracts.CommandCompleted
	})
	cancel()
	<-done

	_, deliveries, acks := srv.state()
	if deliveries != 2 {
		t.Errorf("delivered %d times; want 2 (the first acks were lost)", deliveries)
	}
	if n := env.calls.Load(); n != 1 {
		t.Errorf("executed %d times; want 1", n)
	}
	if last := acks[len(acks)-1]; last.Status != contracts.CommandCompleted {
		t.Errorf("last ack = %s; want the remembered result, COMPLETED", last.Status)
	}
}

// A new interval applies at once: the next poll samples a frame that carries it, so the server
// widens the drone's offline window before the old one runs out. Then frames follow the new
// interval.
func TestNewReportingIntervalTakesEffectAtOnce(t *testing.T) {
	a := newTestAgent(Config{ReportInterval: 2 * time.Second}, &scriptedSource{}, clock.NewFake(t0), nil)
	a.Poll(t0) // frame 1, at the 2 s interval
	if res := a.execute(command("c1", contracts.CommandSetReportingInterval, `{"interval_s":10}`)); res.status != contracts.CommandCompleted {
		t.Fatalf("result = %+v; want COMPLETED", res)
	}
	a.Poll(t0.Add(250 * time.Millisecond))                // frame 2: the interval changed
	a.Poll(t0.Add(5 * time.Second))                       // nothing: 10 s haven't passed
	a.Poll(t0.Add(10*time.Second + 250*time.Millisecond)) // frame 3

	var got []string
	for _, f := range a.tel.TakeNewest(10) {
		got = append(got, fmt.Sprintf("%d@%dms", f.Seq, f.ReportingIntervalMS))
	}
	if want := "[1@2000ms 2@10000ms 3@10000ms]"; fmt.Sprint(got) != want {
		t.Errorf("frames = %v; want %s", got, want)
	}
}

func TestRecentCommandsForgetsTheOldest(t *testing.T) {
	var r recentCommands
	for i := range rememberCommands + 1 {
		r.add(fmt.Sprint(i), commandResult{status: contracts.CommandCompleted})
	}
	if _, ok := r.lookup("0"); ok {
		t.Error("the oldest command is still remembered; the set must stay bounded")
	}
	if res, ok := r.lookup(fmt.Sprint(rememberCommands)); !ok || res.status != contracts.CommandCompleted {
		t.Error("the newest command is forgotten")
	}
	if _, ok := r.lookup(""); ok {
		t.Error("an empty slot matched an empty ID")
	}
}
