package queue

// ring is a fixed-capacity FIFO over one preallocated slice. It never allocates after
// construction. It isn't safe for concurrent use: its owner holds a mutex.
type ring[T any] struct {
	buf  []T
	head int // index of the oldest element
	n    int // number of elements
}

func newRing[T any](capacity int) ring[T] { return ring[T]{buf: make([]T, capacity)} }

func (r *ring[T]) len() int   { return r.n }
func (r *ring[T]) full() bool { return r.n == len(r.buf) }

// push appends v at the newest end. The caller checks full() first.
func (r *ring[T]) push(v T) {
	r.buf[(r.head+r.n)%len(r.buf)] = v
	r.n++
}

// popFront removes and returns the oldest element.
func (r *ring[T]) popFront() (v T, ok bool) {
	if r.n == 0 {
		return v, false
	}
	var zero T
	v, r.buf[r.head] = r.buf[r.head], zero // zero the slot so it doesn't keep strings alive
	r.head = (r.head + 1) % len(r.buf)
	r.n--
	return v, true
}

// popBack removes and returns the newest element.
func (r *ring[T]) popBack() (v T, ok bool) {
	if r.n == 0 {
		return v, false
	}
	i := (r.head + r.n - 1) % len(r.buf)
	var zero T
	v, r.buf[i] = r.buf[i], zero
	r.n--
	return v, true
}

// back returns the newest element without removing it.
func (r *ring[T]) back() (v T, ok bool) {
	if r.n == 0 {
		return v, false
	}
	return r.buf[(r.head+r.n-1)%len(r.buf)], true
}
