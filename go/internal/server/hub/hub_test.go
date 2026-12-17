package hub

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"dronewatch/internal/contracts"
)

func newHub() *Hub { return New(slog.New(slog.NewTextHandler(io.Discard, nil))) }

func logEvent() []contracts.Event {
	return []contracts.Event{{Type: contracts.EventLog, Data: contracts.LogRecord{Message: "hello"}}}
}

func TestPublishNeverBlocks(t *testing.T) {
	h := newHub() // Run isn't started, so nothing drains the queue
	done := make(chan struct{})
	go func() {
		for range inboundQueue + 10 {
			h.Publish(logEvent())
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

func TestClientReceivesFramesWhileAStalledClientDrops(t *testing.T) {
	h := newHub()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.Run(ctx)
	srv := httptest.NewServer(http.HandlerFunc(h.ServeWS))
	defer srv.Close()

	// A stalled client: its queue is full and nobody drains it.
	stalled := make(chan []contracts.Event, 1)
	stalled <- logEvent()
	h.register <- stalled

	dialCtx, dialCancel := context.WithTimeout(ctx, 2*time.Second)
	defer dialCancel()
	conn, resp, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	// The client registers a moment after the dial returns, so keep publishing until a frame
	// arrives. (A Read whose context expires closes the connection, so read once, in the background.)
	got := make(chan []byte, 1)
	go func() {
		if _, data, err := conn.Read(dialCtx); err == nil {
			got <- data
		}
		close(got)
	}()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	var data []byte
wait:
	for {
		select {
		case data = <-got:
			break wait
		case <-tick.C:
			h.Publish(logEvent())
		}
	}
	var frame contracts.ServerFrame
	_ = json.Unmarshal(data, &frame)
	if frame.Type != "batch" || len(frame.Events) != 1 || frame.Events[0].Type != contracts.EventLog {
		t.Fatalf("healthy client got %+v", frame)
	}
	if h.Dropped() == 0 {
		t.Error("the stalled client's events weren't counted as dropped")
	}
}
