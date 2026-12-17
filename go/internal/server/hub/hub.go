// Package hub fans events out to browser WebSocket clients on /ws (§3.4).
//
// Phase 1 is the naive hub: every client gets every event. Phase 8 adds subscriptions, filters,
// batching and lag notices. The house rules already apply: Publish never blocks, queues are
// bounded, and a slow client loses events instead of slowing anyone else.
package hub

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"dronewatch/internal/contracts"
)

const (
	inboundQueue = 1024 // published event slices waiting for fan-out
	clientQueue  = 64   // event slices waiting for one client
	maxClients   = 256
	writeTimeout = 5 * time.Second
)

type Hub struct {
	log        *slog.Logger
	in         chan []contracts.Event
	register   chan chan []contracts.Event
	unregister chan chan []contracts.Event
	done       chan struct{} // closed when Run returns
	clients    atomic.Int64  // open connections, for the maxClients cap
	dropped    atomic.Uint64 // events dropped on full queues (house rule 3)
}

func New(log *slog.Logger) *Hub {
	return &Hub{
		log:        log,
		in:         make(chan []contracts.Event, inboundQueue),
		register:   make(chan chan []contracts.Event),
		unregister: make(chan chan []contracts.Event),
		done:       make(chan struct{}),
	}
}

// Publish queues events for every client. It never blocks: on a full queue it drops them.
func (h *Hub) Publish(events []contracts.Event) {
	select {
	case h.in <- events:
	default:
		h.dropped.Add(uint64(len(events)))
	}
}

func (h *Hub) Dropped() uint64 { return h.dropped.Load() }

// Run fans events out until ctx is cancelled. Only this goroutine touches the client set, so it
// needs no lock; other goroutines change it through register and unregister.
func (h *Hub) Run(ctx context.Context) {
	defer close(h.done)
	clients := make(map[chan []contracts.Event]struct{})
	for {
		select {
		case <-ctx.Done():
			return
		case c := <-h.register:
			clients[c] = struct{}{}
		case c := <-h.unregister:
			delete(clients, c)
		case events := <-h.in:
			for c := range clients {
				select {
				case c <- events:
				default: // this client is behind: drop instead of waiting
					h.dropped.Add(uint64(len(events)))
				}
			}
		}
	}
}

// ServeWS upgrades to a WebSocket and writes one batch frame per published event slice.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	if h.clients.Add(1) > maxClients {
		h.clients.Add(-1)
		http.Error(w, "too many WebSocket clients", http.StatusServiceUnavailable)
		return
	}
	defer h.clients.Add(-1)

	conn, err := websocket.Accept(w, r, nil) // rejects a foreign Origin
	if err != nil {
		return
	}
	defer conn.CloseNow()
	// Clients send nothing yet; CloseRead discards input and cancels ctx when the client leaves.
	ctx := conn.CloseRead(r.Context())

	send := make(chan []contracts.Event, clientQueue)
	select {
	case h.register <- send:
	case <-h.done:
		return
	}
	defer func() {
		select {
		case h.unregister <- send:
		case <-h.done:
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case <-h.done:
			_ = conn.Close(websocket.StatusGoingAway, "server shutting down")
			return
		case events := <-send:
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
}
