package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"go.uber.org/goleak"

	"dronewatch/internal/contracts"
)

// Every test must leave no goroutine behind: a client's reader and writer, and Run, all end
// when their connection or the hub does.
func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func newHub() *Hub { return New(slog.New(slog.NewTextHandler(io.Discard, nil))) }

// running starts a hub and a server for it. Both stop when the test ends.
func running(t *testing.T) (h *Hub, url string, stop func()) {
	t.Helper()
	h = newHub()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.Run(ctx); close(done) }()
	srv := httptest.NewServer(http.HandlerFunc(h.ServeWS))
	var once sync.Once
	stop = func() { once.Do(func() { cancel(); <-done; srv.Close() }) }
	t.Cleanup(stop)
	return h, "ws" + strings.TrimPrefix(srv.URL, "http"), stop
}

func droneState(id string) contracts.Event {
	return contracts.Event{Type: contracts.EventDroneState, Data: contracts.DroneView{ID: id}}
}

func logLine(drone string, src contracts.Source, lvl contracts.Level, msg string) contracts.Event {
	return contracts.Event{Type: contracts.EventLog, Data: contracts.LogRecord{DroneID: drone, Source: src, Level: lvl, Message: msg}}
}

// event is what a test client reads: the fields of the data it checks.
type event struct {
	Type contracts.EventType
	Data struct {
		ID      string          `json:"id"`      // drone_state
		Message string          `json:"message"` // log
		Topic   contracts.Topic `json:"topic"`   // lagged
		Dropped uint64          `json:"dropped"` // lagged
	}
}

func decode(t *testing.T, data []byte) []event {
	var f struct{ Events []event }
	if err := json.Unmarshal(data, &f); err != nil {
		t.Errorf("bad frame %q: %v", data, err)
	}
	return f.Events
}

// dial connects a client and sends msgs. The connection closes when the test ends.
func dial(t *testing.T, url string, msgs ...string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, url, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	conn.SetReadLimit(4 << 20) // a frame can carry a full outbox; browsers have no limit, this client 32 KiB by default
	for _, m := range msgs {
		if err := conn.Write(ctx, websocket.MessageText, []byte(m)); err != nil {
			t.Fatal(err)
		}
	}
	return conn
}

// awaitFirstFrame publishes probe until conn receives a frame, which shows that its
// subscriptions have taken effect, and returns that frame's events.
func awaitFirstFrame(t *testing.T, h *Hub, conn *websocket.Conn, probe contracts.Event) []event {
	t.Helper()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				h.Publish([]contracts.Event{probe})
			}
		}
	})
	defer func() { close(stop); wg.Wait() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("no frame after subscribing: %v", err)
	}
	return decode(t, data)
}

// listener reads a client's frames on its own goroutine, so a test can wait for an event
// without a read timeout (an expired read context closes a coder/websocket connection).
type listener struct {
	mu     sync.Mutex
	events []event
	done   chan struct{}
}

func listen(t *testing.T, conn *websocket.Conn) *listener {
	l := &listener{done: make(chan struct{})}
	go func() {
		defer close(l.done)
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			evs := decode(t, data)
			l.mu.Lock()
			l.events = append(l.events, evs...)
			l.mu.Unlock()
		}
	}()
	t.Cleanup(func() { _ = conn.CloseNow(); <-l.done })
	return l
}

// await waits until an event satisfies ok, and returns every event read so far.
func (l *listener) await(t *testing.T, what string, ok func(event) bool) []event {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		l.mu.Lock()
		events := append([]event(nil), l.events...)
		l.mu.Unlock()
		for _, e := range events {
			if ok(e) {
				return events
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func isState(id string) func(event) bool {
	return func(e event) bool { return e.Type == contracts.EventDroneState && e.Data.ID == id }
}

func isLog(msg string) func(event) bool {
	return func(e event) bool { return e.Type == contracts.EventLog && e.Data.Message == msg }
}

func TestPublishNeverBlocks(t *testing.T) {
	h := newHub() // Run isn't started, so nothing drains the queue
	done := make(chan struct{})
	go func() {
		for range inboundQueue + 10 {
			h.Publish([]contracts.Event{droneState("d")})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a full queue")
	}
	if h.Dropped() != 10 {
		t.Errorf("Dropped() = %d; want 10", h.Dropped())
	}
}

// The logs topic's filter: each field optional, drone a case-insensitive substring.
func TestLogFilterMatching(t *testing.T) {
	line := contracts.LogRecord{DroneID: "drn-0042", Source: contracts.SourceKernel, Level: contracts.LevelWarn}
	tests := []struct {
		name   string
		filter contracts.LogFilter
		want   bool
	}{
		{"empty filter matches all", contracts.LogFilter{}, true},
		{"full drone id", contracts.LogFilter{Drone: "drn-0042"}, true},
		{"id substring", contracts.LogFilter{Drone: "0042"}, true},
		{"prefix shared by many drones", contracts.LogFilter{Drone: "drn-00"}, true},
		{"case-insensitive", contracts.LogFilter{Drone: "DRN-0042"}, true},
		{"other drone", contracts.LogFilter{Drone: "0043"}, false},
		{"level equal to the minimum", contracts.LogFilter{MinLevel: contracts.LevelWarn}, true},
		{"level above the minimum", contracts.LogFilter{MinLevel: contracts.LevelInfo}, true},
		{"level below the minimum", contracts.LogFilter{MinLevel: contracts.LevelError}, false},
		{"same source", contracts.LogFilter{Source: contracts.SourceKernel}, true},
		{"other source", contracts.LogFilter{Source: contracts.SourceAgent}, false},
		{"all fields match", contracts.LogFilter{Drone: "42", MinLevel: contracts.LevelDebug, Source: contracts.SourceKernel}, true},
		{"one field fails", contracts.LogFilter{Drone: "42", MinLevel: contracts.LevelCritical, Source: contracts.SourceKernel}, false},
	}
	for _, tt := range tests {
		c := &client{}
		c.apply(contracts.ClientMessage{Op: "subscribe", Topic: contracts.TopicLogs, Filter: tt.filter})
		if got := c.wants(contracts.Event{Type: contracts.EventLog, Data: line}); got != tt.want {
			t.Errorf("%s: matches = %v; want %v", tt.name, got, tt.want)
		}
	}
}

func TestClientMessageValidation(t *testing.T) {
	tests := []struct {
		msg  string
		want bool
	}{
		{`{"op":"subscribe","topic":"fleet"}`, true},
		{`{"op":"subscribe","topic":"logs","filter":{"drone":"drn-00","min_level":"WARN","source":"kernel"}}`, true},
		{`{"op":"unsubscribe","topic":"logs"}`, true},
		{`{"op":"subscribe","topic":"telemetry"}`, false},
		{`{"op":"tail","topic":"logs"}`, false},
		{`{"op":"subscribe","topic":"logs","filter":{"min_level":"LOUD"}}`, false},
		{`{"op":"subscribe","topic":"logs","filter":{"source":"radio"}}`, false},
		{`{"op":"subscribe","topic":"logs","filter":{"drone":"` + strings.Repeat("x", 65) + `"}}`, false},
		{`{"op":"subscribe","topic":"fleet","drone":"drn-0042"}`, true},
		{`{"op":"subscribe","topic":"fleet","drone":"drn 0042"}`, false},
		{`{"op":"subscribe","topic":"fleet","drone":"` + strings.Repeat("x", 65) + `"}`, false},
		{`{"op":"subscribe","topic":"logs","drone":"drn-0042"}`, false}, // logs narrow with filter.drone
	}
	for _, tt := range tests {
		var m contracts.ClientMessage
		if err := json.Unmarshal([]byte(tt.msg), &m); err != nil {
			t.Fatal(err)
		}
		if got := valid(m); got != tt.want {
			t.Errorf("valid(%s) = %v; want %v", tt.msg, got, tt.want)
		}
	}
}

// The fleet topic narrowed to one drone: only that drone's states, alerts and commands, by
// exact ID; subscribing again without a drone widens it to the whole fleet.
func TestFleetDroneFilter(t *testing.T) {
	mine := []contracts.Event{
		droneState("drn-0042"),
		{Type: contracts.EventAlert, Data: contracts.Alert{DroneID: "drn-0042"}},
		{Type: contracts.EventCommand, Data: contracts.Command{DroneID: "drn-0042"}},
	}
	others := []contracts.Event{
		droneState("drn-0043"),
		droneState("DRN-0042"), // exact, unlike the log filter
		{Type: contracts.EventAlert, Data: contracts.Alert{DroneID: "drn-00421"}},
		{Type: contracts.EventCommand, Data: contracts.Command{DroneID: "drn-004"}},
	}
	wantAll := func(step string, evs []contracts.Event, c *client, want bool) {
		t.Helper()
		for _, ev := range evs {
			if got := c.wants(ev); got != want {
				t.Errorf("%s: wants(%s %+v) = %v; want %v", step, ev.Type, ev.Data, got, want)
			}
		}
	}
	c := &client{}
	c.apply(contracts.ClientMessage{Op: "subscribe", Topic: contracts.TopicFleet, Drone: "drn-0042"})
	wantAll("narrowed", mine, c, true)
	wantAll("narrowed", others, c, false)

	c.apply(contracts.ClientMessage{Op: "subscribe", Topic: contracts.TopicFleet})
	wantAll("widened", others, c, true)

	c.apply(contracts.ClientMessage{Op: "subscribe", Topic: contracts.TopicFleet, Drone: "drn-0042"})
	c.apply(contracts.ClientMessage{Op: "unsubscribe", Topic: contracts.TopicFleet})
	wantAll("unsubscribed", mine, c, false)
}

// Over a real WebSocket, a client narrowed to one drone gets none of the others' events.
func TestNarrowedFleetClientGetsOneDrone(t *testing.T) {
	h, url, _ := running(t)
	conn := dial(t, url, `{"op":"subscribe","topic":"fleet","drone":"drn-0042"}`)
	awaitFirstFrame(t, h, conn, droneState("drn-0042"))
	l := listen(t, conn)

	h.Publish([]contracts.Event{
		droneState("drn-0001"),
		{Type: contracts.EventAlert, Data: contracts.Alert{ID: "other", DroneID: "drn-0001"}},
		{Type: contracts.EventAlert, Data: contracts.Alert{ID: "end", DroneID: "drn-0042"}},
	})
	for _, e := range l.await(t, "the end alert", func(e event) bool { return e.Data.ID == "end" }) {
		if e.Data.ID == "drn-0001" || e.Data.ID == "other" {
			t.Errorf("the client narrowed to drn-0042 got %s %q", e.Type, e.Data.ID)
		}
	}
}

// A browser that offers permessage-deflate gets compressed frames, and they decode intact.
func TestFramesAreCompressed(t *testing.T) {
	h, url, _ := running(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{CompressionMode: websocket.CompressionNoContextTakeover})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	if ext := resp.Header.Get("Sec-WebSocket-Extensions"); !strings.Contains(ext, "permessage-deflate") {
		t.Fatalf("Sec-WebSocket-Extensions = %q; want permessage-deflate", ext)
	}
	conn.SetReadLimit(4 << 20)
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"op":"subscribe","topic":"fleet"}`)); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("x", 600) // above the 512-byte threshold, so the frame is compressed
	if events := awaitFirstFrame(t, h, conn, droneState(id)); len(events) == 0 || events[0].Data.ID != id {
		t.Errorf("compressed frame decoded to %+v; want drone_state %s…", events, id[:8])
	}
}

// Over a real WebSocket: a client gets the topics it subscribed to, logs only through its
// filter, and nothing more once it unsubscribes.
func TestSubscriptionsSelectWhatAClientGets(t *testing.T) {
	h, url, _ := running(t)
	fleet := dial(t, url, `{"op":"subscribe","topic":"fleet"}`)
	awaitFirstFrame(t, h, fleet, droneState("probe"))
	logs := dial(t, url, `{"op":"subscribe","topic":"logs","filter":{"drone":"0042","min_level":"WARN","source":"kernel"}}`)
	awaitFirstFrame(t, h, logs, logLine("drn-0042", contracts.SourceKernel, contracts.LevelError, "probe"))
	fleetL, logsL := listen(t, fleet), listen(t, logs)

	h.Publish([]contracts.Event{
		droneState("drn-0042"),
		logLine("drn-0042", contracts.SourceKernel, contracts.LevelWarn, "match"),
		logLine("drn-0042", contracts.SourceKernel, contracts.LevelInfo, "below WARN"),
		logLine("drn-0001", contracts.SourceKernel, contracts.LevelError, "other drone"),
		logLine("drn-0042", contracts.SourceAgent, contracts.LevelError, "other source"),
		droneState("end"),
		logLine("drn-0042", contracts.SourceKernel, contracts.LevelCritical, "end"),
	})
	for _, e := range fleetL.await(t, "the fleet client's end marker", isState("end")) {
		if e.Type != contracts.EventDroneState {
			t.Errorf("the fleet-only client got a %s event", e.Type)
		}
	}
	var got []string
	for _, e := range logsL.await(t, "the log client's end marker", isLog("end")) {
		if e.Type != contracts.EventLog {
			t.Errorf("the logs-only client got a %s event", e.Type)
		} else if e.Data.Message != "probe" {
			got = append(got, e.Data.Message)
		}
	}
	if strings.Join(got, ",") != "match,end" {
		t.Errorf("the log client got %v; want only the lines that pass its filter: [match end]", got)
	}

	// Unsubscribe from logs and subscribe to fleet. Run applies a client's messages in order, so
	// once a fleet event arrives the unsubscribe is in effect too.
	ctx := context.Background()
	for _, m := range []string{`{"op":"unsubscribe","topic":"logs"}`, `{"op":"subscribe","topic":"fleet"}`} {
		if err := logs.Write(ctx, websocket.MessageText, []byte(m)); err != nil {
			t.Fatal(err)
		}
	}
	for done := false; !done; {
		h.Publish([]contracts.Event{droneState("switched")})
		select {
		case <-time.After(10 * time.Millisecond):
		case <-logsL.done:
			t.Fatal("connection closed")
		}
		logsL.mu.Lock()
		done = len(logsL.events) > 0 && isState("switched")(logsL.events[len(logsL.events)-1])
		logsL.mu.Unlock()
	}
	h.Publish([]contracts.Event{logLine("drn-0042", contracts.SourceKernel, contracts.LevelCritical, "after unsubscribe"), droneState("end2")})
	for _, e := range logsL.await(t, "the end2 marker", isState("end2")) {
		if isLog("after unsubscribe")(e) {
			t.Error("a log line arrived after unsubscribing from logs")
		}
	}
}

// A client that stops taking events doesn't slow the publisher or the other
// clients. Its outbox fills, the rest of its events are dropped and counted, and its next frame
// starts with a lagged event so it can refetch. The stalled client is registered directly: an
// outbox that no writer drains is what Run sees when a browser stops reading and its writer is
// stuck in a write.
func TestStalledClientLagsWithoutSlowingOthers(t *testing.T) {
	h, url, _ := running(t)
	healthy := dial(t, url, `{"op":"subscribe","topic":"fleet"}`)
	awaitFirstFrame(t, h, healthy, droneState("probe"))
	healthyL := listen(t, healthy)

	stalled := &client{out: make(chan contracts.Event, clientQueue), fleet: true}
	h.register <- stalled

	// Publish more than an outbox holds, in chunks the healthy client takes in one flush each:
	// it keeps up, while the stalled client's outbox overflows.
	const burst, chunk = clientQueue + 100, 500
	published := 0
	for sent := 0; sent < burst; sent += chunk {
		events := make([]contracts.Event, 0, chunk+1)
		for range min(chunk, burst-sent) {
			events = append(events, droneState("burst"))
		}
		marker := fmt.Sprint("chunk-", sent)
		events = append(events, droneState(marker))
		start := time.Now()
		h.Publish(events)
		if took := time.Since(start); took > time.Second {
			t.Errorf("Publish took %v with a stalled client; it must never wait for one", took)
		}
		published += len(events)
		healthyL.await(t, "the healthy client to get "+marker, isState(marker))
	}

	// Run has fanned out the last marker, so it is done with the stalled client too.
	events := stalled.take()
	if len(events) != clientQueue+1 || events[0].Type != contracts.EventLagged {
		t.Fatalf("stalled client's next frame has %d events, first %s; want lagged, then its full outbox", len(events), events[0].Type)
	}
	if l := events[0].Data.(contracts.Lagged); l.Topic != contracts.TopicFleet || l.Dropped < uint64(published-clientQueue) {
		t.Errorf("lagged = %+v; want topic fleet and at least %d dropped", l, published-clientQueue)
	}
	if again := stalled.take(); len(again) != 0 {
		t.Errorf("a second take returned %d events; the lagged count must reset once reported", len(again))
	}
}

// Stopping the hub closes every client with "going away", and their goroutines end (TestMain
// checks for leaks).
func TestStoppingTheHubClosesClients(t *testing.T) {
	h, url, stop := running(t)
	conn := dial(t, url, `{"op":"subscribe","topic":"fleet"}`)
	awaitFirstFrame(t, h, conn, droneState("probe"))
	go stop()
	for {
		_, _, err := conn.Read(context.Background())
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusGoingAway {
				t.Errorf("connection ended with %v; want status going away", err)
			}
			return
		}
	}
}

// A page on another site can't open the feed through a visitor's browser.
func TestForeignOriginIsRejected(t *testing.T) {
	_, url, _ := running(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}} // no idle connection left behind
	_, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"Origin": {"https://evil.example"}},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, websocket.ErrBadStatus) || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("dial from a foreign origin: %v; want 403", err)
	}
}
