// Package shipper delivers batches to POST /v1/ingest with at-least-once semantics.
//
// A batch is encoded once. Every retry sends those same bytes, so the idempotency keys
// (drone_id, boot_id, seq) and the batch_id never change, and the server's ON CONFLICT DO
// NOTHING makes a repeat harmless. That is how a lost response, a timeout or a 503 can't cause
// loss or duplicates.
package shipper

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"dronewatch/internal/contracts"
)

// defaultBackoffMax stays below the server's offline window (OFFLINE_AFTER, 15 s), so a healthy
// drone that is retrying still reaches the server within it. With 30 s, a server restart after an
// outage marked a quarter of the fleet OFFLINE: their next retry came after the server's
// startup grace had ended.
const defaultBackoffMax = 10 * time.Second

// Config sets up a Shipper. Only URL and Client are required.
type Config struct {
	URL            string         // the full ingest URL
	Client         *http.Client   // shared by every drone of the process (see NewTransport)
	AttemptTimeout time.Duration  // per HTTP attempt; default 10 s
	BackoffBase    time.Duration  // first retry ceiling; default 500 ms
	BackoffMax     time.Duration  // ceiling for every later retry; default 10 s (see defaultBackoffMax)
	Rand           func() float64 // in [0, 1); default math/rand/v2. Tests pass a fixed one
	Log            *slog.Logger   // one line per failed attempt; default discards
}

// Stats are the shipper's counters.
type Stats struct {
	Attempts  uint64 // HTTP requests made
	Retries   uint64 // attempts that failed and will be repeated
	Delivered uint64 // batches the server accepted
	Rejected  uint64 // batches dropped because the server said they can never be accepted
}

type Shipper struct {
	cfg Config
	st  struct{ attempts, retries, delivered, rejected atomic.Uint64 }
}

func New(cfg Config) *Shipper {
	if cfg.AttemptTimeout <= 0 {
		cfg.AttemptTimeout = 10 * time.Second
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = 500 * time.Millisecond
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = defaultBackoffMax
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Float64
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Shipper{cfg: cfg}
}

func (s *Shipper) Stats() Stats {
	return Stats{
		Attempts: s.st.attempts.Load(), Retries: s.st.retries.Load(),
		Delivered: s.st.delivered.Load(), Rejected: s.st.rejected.Load(),
	}
}

// RejectedError means the server refused a batch in a way a retry can't fix (a 4xx other than
// 408 and 429). The batch has been dropped.
type RejectedError struct {
	Status int
	Msg    string
}

func (e *RejectedError) Error() string {
	return fmt.Sprintf("server rejected the batch: %d %s", e.Status, e.Msg)
}

// Send delivers one batch, retrying until the server accepts it. It returns:
//
//   - nil once the server answered 200;
//   - *RejectedError for a 400, 413 or any other non-retryable 4xx: the batch is dropped and an
//     ERROR line is logged (it can never succeed, so resending it would only block the drone);
//   - the context's error if ctx ends first.
//
// A network error, a timeout, 408, 429 and any 5xx are retried with the same bytes after a
// full-jitter exponential backoff, and a Retry-After header is a floor for that wait.
func (s *Shipper) Send(ctx context.Context, b *contracts.IngestBatch) error {
	body, err := Encode(b)
	if err != nil {
		// Can't happen for our own types; treat it like a rejected batch rather than looping.
		s.st.rejected.Add(1)
		s.cfg.Log.Error("batch dropped: encoding failed", "batch_id", b.BatchID, "err", err)
		return fmt.Errorf("encode batch: %w", err)
	}
	for attempt := 0; ; attempt++ {
		res := s.try(ctx, body)
		if res.err == nil && res.status/100 == 2 { // checked first: a delivery stands even if ctx just ended
			s.st.delivered.Add(1)
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if res.err == nil && !Retryable(res.status) {
			s.st.rejected.Add(1)
			s.cfg.Log.Error("batch dropped: server rejected it", "batch_id", b.BatchID,
				"status", res.status, "response", res.msg)
			return &RejectedError{Status: res.status, Msg: res.msg}
		}

		wait := Backoff(attempt, s.cfg.BackoffBase, s.cfg.BackoffMax, s.cfg.Rand())
		wait = max(wait, min(res.retryAfter, s.cfg.BackoffMax))
		s.st.retries.Add(1)
		s.cfg.Log.Warn("ingest attempt failed, will retry the same batch", "batch_id", b.BatchID,
			"attempt", attempt+1, "status", res.status, "err", res.err, "retry_in", wait.Round(time.Millisecond))
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
}

type result struct {
	status     int   // 0 when there was no HTTP response
	err        error // transport error or timeout
	msg        string
	retryAfter time.Duration
}

func (s *Shipper) try(ctx context.Context, body []byte) result {
	s.st.attempts.Add(1)
	ctx, cancel := context.WithTimeout(ctx, s.cfg.AttemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return result{err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := s.cfg.Client.Do(req)
	if err != nil {
		return result{err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) // drain, so the connection is reused
	return result{status: resp.StatusCode, msg: string(bytes.TrimSpace(msg)), retryAfter: retryAfter(resp)}
}

// Retryable says whether a response with this status may succeed if the same request is sent
// again.
func Retryable(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

// RetryWait is how long to wait before retry number attempt (from 0) of another request to the
// server, such as a command poll: the shipper's backoff, with its ceiling lowered to ceiling.
func (s *Shipper) RetryWait(attempt int, ceiling time.Duration) time.Duration {
	return Backoff(attempt, s.cfg.BackoffBase, min(ceiling, s.cfg.BackoffMax), s.cfg.Rand())
}

// Backoff is full-jitter exponential backoff: a random wait between 0 and min(max, base·2^attempt).
// attempt counts from 0, and r is a random number in [0, 1). Spreading retries over the whole
// range keeps a thousand drones that failed together from retrying together.
func Backoff(attempt int, base, maxWait time.Duration, r float64) time.Duration {
	ceiling := base
	for range attempt { // doubling in a loop can't overflow: it stops at maxWait
		if ceiling >= maxWait {
			break
		}
		ceiling *= 2
	}
	return time.Duration(r * float64(min(ceiling, maxWait)))
}

// retryAfter reads a Retry-After header in whole seconds, the form our server sends.
func retryAfter(resp *http.Response) time.Duration {
	secs, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || secs < 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Encode renders the batch as gzip-compressed JSON, the body of POST /v1/ingest.
func Encode(b *contracts.IngestBatch) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if err := json.NewEncoder(gz).Encode(b); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// NewTransport returns the one HTTP transport that a whole fleet of agents in a process shares.
// Each drone has at most two requests in flight, a batch and a command poll or ack, so 2 idle
// connections per drone keeps every one of them for reuse.
func NewTransport(drones int) *http.Transport {
	n := max(2*drones, 2)
	return &http.Transport{
		MaxIdleConns:        n,
		MaxIdleConnsPerHost: n,
		IdleConnTimeout:     90 * time.Second,
	}
}
