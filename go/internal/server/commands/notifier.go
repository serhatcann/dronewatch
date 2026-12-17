package commands

import "sync"

// Notifier wakes the long-polls that wait for a drone's commands. Each drone that has someone
// waiting has one channel; Notify closes it, which wakes every waiter at once, and the next Wait
// makes a new one (close and replace). A closed channel stays closed, so a waiter that reaches
// its select after the Notify still wakes.
//
// A drone is in the map only while a long-poll waits for it, so the map is bounded by the number
// of open long-polls, not by every drone ID a client ever sent. The zero value is ready to use,
// and it is safe for concurrent use.
type Notifier struct {
	mu    sync.Mutex
	waits map[string]*waiters
}

type waiters struct {
	ch chan struct{}
	n  int // long-polls holding ch
}

// Wait returns a channel that the next Notify for drone closes, and done, which the caller must
// call once when it stops waiting.
func (n *Notifier) Wait(drone string) (woken <-chan struct{}, done func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.waits == nil {
		n.waits = make(map[string]*waiters)
	}
	w := n.waits[drone]
	if w == nil {
		w = &waiters{ch: make(chan struct{})}
		n.waits[drone] = w
	}
	w.n++
	return w.ch, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		w.n--
		if w.n == 0 && n.waits[drone] == w { // not replaced by a Notify meanwhile
			delete(n.waits, drone)
		}
	}
}

// Notify wakes everyone waiting for drone's commands. With no one waiting it does nothing: the
// next long-poll reads the new command from the database before it waits.
func (n *Notifier) Notify(drone string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if w := n.waits[drone]; w != nil {
		close(w.ch)
		delete(n.waits, drone)
	}
}
