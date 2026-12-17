package sim

import (
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"dronewatch/internal/platform/clock"
)

const (
	loseRate     = 0.10 // share of requests whose response is lost
	outageEvery  = 3 * time.Minute
	outageLength = 30 * time.Second // longer than the server's 15 s offline window
)

// Errors a ChaosTransport makes up. To the agent they look like any network failure.
var (
	errOutage       = errors.New("chaos: network outage")
	errResponseLost = errors.New("chaos: response lost")
)

// ChaosTransport is the flaky drones' network: an http.RoundTripper with two faults.
//   - An outage of 30 s in every 3 minutes, at an offset of its own: every request fails
//     without reaching the server. The drone goes OFFLINE; its agent buffers and retries, then
//     ships its newest frame first and backfills the rest, so the server receives frames out
//     of order.
//   - Lost responses: the server stores the batch, but the agent never hears back, so it
//     resends it and the server sees duplicates.
//
// Given its clock and random source it always makes the same decisions. Safe for concurrent use.
type ChaosTransport struct {
	next   http.RoundTripper
	clk    clock.Clock
	offset time.Duration // where this drone's outage falls in the cycle

	mu  sync.Mutex // guards rng
	rng *rand.Rand
}

func NewChaosTransport(next http.RoundTripper, clk clock.Clock, rng *rand.Rand) *ChaosTransport {
	return &ChaosTransport{next: next, clk: clk, rng: rng, offset: time.Duration(rng.Int64N(int64(outageEvery)))}
}

func (c *ChaosTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if c.inOutage() {
		if req.Body != nil {
			_ = req.Body.Close() // a RoundTripper must close the body, even when it fails
		}
		return nil, errOutage
	}
	c.mu.Lock()
	lose := c.rng.Float64() < loseRate
	c.mu.Unlock()

	resp, err := c.next.RoundTrip(req)
	if err != nil || !lose {
		return resp, err
	}
	// Read the whole response first, so the server has finished with the request.
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return nil, errResponseLost
}

func (c *ChaosTransport) inOutage() bool {
	t := time.Duration(c.clk.Now().UnixNano()) + c.offset
	return t%outageEvery < outageLength
}
