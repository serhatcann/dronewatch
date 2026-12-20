// Package hub fans events out to browser WebSocket clients on /ws.
//
// Each piece of state has one owner, so the hub needs no locks around it:
//
//   - Publish puts an event slice on a bounded inbound channel and never blocks. When the channel
//     is full, the events are dropped and counted.
//   - Run, one goroutine, owns the clients and their subscriptions. It matches each event against
//     every client's topics, fleet drone and log filter, and offers it to the client's bounded outbox without
//     blocking. A full outbox drops the event and counts it, and the client is told with a
//     lagged event so it can refetch its snapshots.
//   - Per client, the ServeWS goroutine reads subscribe and unsubscribe messages, and a writer
//     goroutine sends the outbox as one batch frame every flushEvery, with a write deadline.
//
// A slow or stalled client therefore loses its own events, and nobody else waits for it.
package hub

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"dronewatch/internal/contracts"
)

const (
	inboundQueue     = 1024                   // published event slices waiting for fan-out
	clientQueue      = 1024                   // events waiting for one client: a few flushes' worth at fleet rates
	maxClients       = 256                    // open WebSockets
	flushEvery       = 150 * time.Millisecond // one frame per client per tick, so the UI renders at most ~7 times a second
	writeTimeout     = 5 * time.Second        // a client that takes longer to accept a frame is disconnected
	maxClientMessage = 1 << 10                // bytes; subscribe messages are tiny
)

// topics indexes a client's per-topic drop counters.
var topics = [...]contracts.Topic{contracts.TopicFleet, contracts.TopicLogs}

func topicIndex(t contracts.Topic) int {
	if t == contracts.TopicLogs {
		return 1
	}
	return 0
}

type client struct {
	out chan contracts.Event
	// dropped counts, per topic, the events dropped since the last lagged event. Run adds to
	// it; the writer takes it.
	dropped [len(topics)]atomic.Uint64

	// Owned by Run.
	fleet      bool
	fleetDrone string               // when set, only this drone's fleet events
	logs       *contracts.LogFilter // nil when not subscribed to logs
}

// subscription is a client's subscribe or unsubscribe message, on its way to Run.
type subscription struct {
	c   *client
	msg contracts.ClientMessage
}

type Hub struct {
	log        *slog.Logger
	in         chan []contracts.Event
	register   chan *client
	unregister chan *client
	subscribe  chan subscription
	done       chan struct{} // closed when Run returns
	clients    atomic.Int64  // open connections, for the maxClients cap
	dropped    atomic.Uint64 // events dropped on a full queue, inbound or a client's (house rule 3)
}

func New(log *slog.Logger) *Hub {
	return &Hub{
		log:        log,
		in:         make(chan []contracts.Event, inboundQueue),
		register:   make(chan *client),
		unregister: make(chan *client),
		subscribe:  make(chan subscription),
		done:       make(chan struct{}),
	}
}

// Publish queues events for the clients. It never blocks: on a full queue it drops them.
func (h *Hub) Publish(events []contracts.Event) {
	select {
	case h.in <- events:
	default:
		h.dropped.Add(uint64(len(events)))
	}
}

// Dropped is how many events were dropped, for the inbound queue and every client together.
func (h *Hub) Dropped() uint64 { return h.dropped.Load() }

// Run fans events out until ctx is cancelled. It never blocks on a client.
func (h *Hub) Run(ctx context.Context) {
	defer close(h.done)
	clients := make(map[*client]struct{})
	for {
		select {
		case <-ctx.Done():
			return
		case c := <-h.register:
			clients[c] = struct{}{}
		case c := <-h.unregister:
			delete(clients, c)
		case s := <-h.subscribe:
			s.c.apply(s.msg)
		case events := <-h.in:
			for c := range clients {
				for _, ev := range events {
					if c.wants(ev) {
						h.offer(c, ev)
					}
				}
			}
		}
	}
}

// apply changes the client's subscriptions. Run calls it; the message is already validated.
func (c *client) apply(m contracts.ClientMessage) {
	on := m.Op == "subscribe"
	if m.Topic == contracts.TopicFleet {
		c.fleet, c.fleetDrone = on, ""
		if on {
			c.fleetDrone = m.Drone
		}
		return
	}
	c.logs = nil
	if on {
		f := m.Filter
		f.Drone = strings.ToLower(f.Drone)
		c.logs = &f
	}
}

func (c *client) wants(ev contracts.Event) bool {
	if contracts.TopicOf(ev.Type) == contracts.TopicFleet {
		return c.fleet && (c.fleetDrone == "" || droneOf(ev) == c.fleetDrone)
	}
	l, ok := ev.Data.(contracts.LogRecord)
	return ok && c.logs != nil && matches(*c.logs, l)
}

// droneOf is the drone a fleet event is about.
func droneOf(ev contracts.Event) string {
	switch d := ev.Data.(type) {
	case contracts.DroneView:
		return d.ID
	case contracts.Alert:
		return d.DroneID
	case contracts.Command:
		return d.DroneID
	}
	return ""
}

// matches reports whether log line l passes filter f. f.Drone is lower case.
func matches(f contracts.LogFilter, l contracts.LogRecord) bool {
	if f.Source != "" && l.Source != f.Source {
		return false
	}
	if f.MinLevel != "" {
		lowest, _ := f.MinLevel.Rank()
		if rank, _ := l.Level.Rank(); rank < lowest {
			return false
		}
	}
	return f.Drone == "" || strings.Contains(strings.ToLower(l.DroneID), f.Drone)
}

// offer puts ev in the client's outbox, or drops and counts it if the outbox is full.
func (h *Hub) offer(c *client, ev contracts.Event) {
	select {
	case c.out <- ev:
	default:
		c.dropped[topicIndex(contracts.TopicOf(ev.Type))].Add(1)
		h.dropped.Add(1)
	}
}

// take empties the client's outbox without blocking: first a lagged event for each topic that
// lost events since the last take, then the queued events, oldest first.
func (c *client) take() []contracts.Event {
	var events []contracts.Event
	for i, t := range topics {
		if n := c.dropped[i].Swap(0); n > 0 {
			events = append(events, contracts.Event{Type: contracts.EventLagged, Data: contracts.Lagged{Topic: t, Dropped: n}})
		}
	}
	for range len(c.out) {
		events = append(events, <-c.out) // only take receives, so len(c.out) events are there
	}
	return events
}

// ServeWS serves one WebSocket client until it leaves, its writes time out, or the hub stops.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	if h.clients.Add(1) > maxClients {
		h.clients.Add(-1)
		http.Error(w, "too many WebSocket clients", http.StatusServiceUnavailable)
		return
	}
	defer h.clients.Add(-1)

	// Accept rejects a browser request from another origin (Origin's host must be the request's
	// Host), so another site can't open the feed with the user's browser.
	//
	// Frames are repetitive JSON, so permessage-deflate makes them about 7 times smaller. Without
	// context takeover each frame is compressed on its own by a pooled compressor; with it, every
	// connection would hold its own (about 1.2 MB each).
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionNoContextTakeover})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(maxClientMessage)

	c := &client{out: make(chan contracts.Event, clientQueue)}
	if !h.send(h.register, c) {
		return
	}
	defer h.send(h.unregister, c)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() {
		defer cancel() // a failed write ends the reader too
		h.write(ctx, conn, c)
	})
	h.read(ctx, conn, c)
	cancel()
	wg.Wait()
}

// send hands c to Run on ch, unless the hub has stopped.
func (h *Hub) send(ch chan<- *client, c *client) bool {
	select {
	case ch <- c:
		return true
	case <-h.done:
		return false
	}
}

// read passes the client's valid messages to Run until the connection ends. An invalid message
// is ignored: it can't change what the client gets.
func (h *Hub) read(ctx context.Context, conn *websocket.Conn, c *client) {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var msg contracts.ClientMessage
		if err := json.Unmarshal(data, &msg); err != nil || !valid(msg) {
			h.log.Debug("ignored WebSocket message", "msg", string(data))
			continue
		}
		select {
		case h.subscribe <- subscription{c: c, msg: msg}:
		case <-ctx.Done():
			return
		case <-h.done:
			return
		}
	}
}

func valid(m contracts.ClientMessage) bool {
	return (m.Op == "subscribe" || m.Op == "unsubscribe") &&
		(m.Topic == contracts.TopicFleet || m.Topic == contracts.TopicLogs) &&
		(m.Drone == "" || m.Topic == contracts.TopicFleet && contracts.ValidDroneID(m.Drone)) &&
		m.Filter.Valid()
}

// write sends the outbox as one batch frame every flushEvery. It returns when ctx ends, a write
// fails or times out, or the hub stops, in which case it closes the connection politely.
func (h *Hub) write(ctx context.Context, conn *websocket.Conn, c *client) {
	tick := time.NewTicker(flushEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.done:
			_ = conn.Close(websocket.StatusGoingAway, "server shutting down")
			return
		case <-tick.C:
		}
		events := c.take()
		if len(events) == 0 {
			continue
		}
		frame, err := json.Marshal(contracts.ServerFrame{Type: "batch", Events: events})
		if err != nil {
			h.log.Error("encode frame", "err", err)
			return
		}
		wctx, cancel := context.WithTimeout(ctx, writeTimeout)
		err = conn.Write(wctx, websocket.MessageText, frame)
		cancel()
		if err != nil {
			return
		}
	}
}
