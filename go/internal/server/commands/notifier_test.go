package commands

import "testing"

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestNotifyWakesEveryWaiterOfThatDroneOnly(t *testing.T) {
	var n Notifier
	a1, done1 := n.Wait("drn-0001")
	a2, done2 := n.Wait("drn-0001")
	b, doneB := n.Wait("drn-0002")

	n.Notify("drn-0001")
	if !closed(a1) || !closed(a2) {
		t.Error("a waiter for drn-0001 was not woken")
	}
	if closed(b) {
		t.Error("drn-0002's waiter was woken by drn-0001's command")
	}

	// A wait that starts after the Notify waits for the next one (close and replace).
	next, doneNext := n.Wait("drn-0001")
	if closed(next) {
		t.Error("a new wait started already woken")
	}
	n.Notify("drn-0001")
	if !closed(next) {
		t.Error("the second Notify didn't wake the new waiter")
	}
	for _, done := range []func(){done1, done2, doneB, doneNext} {
		done()
	}
}

func TestNotifyWithNoWaiterIsANoOp(t *testing.T) {
	var n Notifier
	n.Notify("drn-0001")
	ch, done := n.Wait("drn-0001")
	defer done()
	if closed(ch) {
		t.Error("a Notify with no one waiting woke a later waiter")
	}
}

// The map holds a drone only while someone waits for it: it is bounded by the open long-polls,
// whatever drone IDs clients send.
func TestNotifierForgetsDronesNoOneWaitsFor(t *testing.T) {
	var n Notifier
	_, done1 := n.Wait("drn-0001")
	_, done2 := n.Wait("drn-0001")
	_, done3 := n.Wait("drn-0003")
	n.Notify("drn-0003")
	done1()
	if len(n.waits) != 1 {
		t.Errorf("map holds %d drones; want 1 (drn-0001 still has a waiter)", len(n.waits))
	}
	done2()
	done3()
	if len(n.waits) != 0 {
		t.Errorf("map holds %d drones after every wait ended; want 0", len(n.waits))
	}
}
