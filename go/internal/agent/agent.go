package agent

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"dronewatch/internal/agent/kbridge"
	"dronewatch/internal/agent/queue"
	"dronewatch/internal/agent/shipper"
	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
)

// Limits of the pipeline. They are constants because nothing needs to change them at run time.
const (
	telemetryCap    = 300 // frames held while the server is unreachable
	eventsPerPoll   = 256 // kernel events read per Read call
	readsPerPoll    = 4   // Read calls per poll at most: 1,024 events per poll, 4,096/s
	maxLogsPerBatch = 500
	dropReportEvery = 10 * time.Second
	minShippedLevel = slog.LevelInfo // the agent's own DEBUG lines stay local
)

// Config describes one agent. DroneID, BootID, Shipper.URL and Shipper.Client have no default;
// zero values elsewhere take the defaults noted per field.
type Config struct {
	DroneID     string
	BootID      string // a fresh UUID on every start: a new run restarts the seq counters
	FirmwareVer string

	ReportInterval time.Duration // how often telemetry is sampled at start; default 2 s. A command can change it
	PollEvery      time.Duration // how often kernel events are read; default 250 ms
	FlushEvery     time.Duration // how often a batch is sent when nothing is backlogged; default 1 s

	Queue   queue.Config   // default: high lane 512, normal lane 256
	Shipper shipper.Config // transport settings; Log is filled in by the agent

	// CommandsURL is the server's GET /v1/agent/commands endpoint; acks go to
	// {CommandsURL}/{id}/ack. Empty means the agent takes no commands.
	CommandsURL string
}

func (c *Config) setDefaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&c.ReportInterval, 2*time.Second)
	def(&c.PollEvery, 250*time.Millisecond)
	def(&c.FlushEvery, time.Second)
	if c.Queue.HighCap <= 0 {
		c.Queue.HighCap = 512
	}
	if c.Queue.NormalCap <= 0 {
		c.Queue.NormalCap = 256
	}
}

// Agent is one drone's pipeline. Run starts it; Poll and Flush are its two steps, exposed so a
// test can drive them with a fake clock.
type Agent struct {
	cfg  Config
	src  kbridge.Source
	env  Env
	clk  clock.Clock
	enr  *Enricher
	q    *queue.Queue
	tel  *queue.TelemetryBuffer
	ship *shipper.Shipper
	log  *slog.Logger

	interval atomic.Int64 // telemetry interval in ns: set by a command, read by the polling goroutine

	// Owned by the polling goroutine.
	events   []kbridge.KEvent
	lastKSeq uint32 // kernel seq of the last event read; 0 before the first
	telSeq   uint64
	lastTel  time.Time
	lastIv   time.Duration // the interval lastTel was sampled under

	// Owned by the flushing goroutine.
	lastDropReport time.Time
	reported       dropCounts
	newestSent     uint64 // seq of the newest frame put in a batch so far

	// Owned by the command goroutine.
	recent recentCommands
}

// dropCounts is what the drop report compares against: cumulative counts at the last report.
type dropCounts struct {
	levels    [5]uint64
	telemetry uint64
}

// New builds an agent. base is the process logger, or nil: the agent's own log lines go to it
// as well as into the pipeline.
func New(cfg Config, src kbridge.Source, env Env, clk clock.Clock, base *slog.Logger) *Agent {
	cfg.setDefaults()
	a := &Agent{
		cfg:    cfg,
		src:    src,
		env:    env,
		clk:    clk,
		enr:    NewEnricher(cfg.DroneID, cfg.BootID, cfg.FirmwareVer, env),
		q:      queue.New(cfg.Queue),
		tel:    queue.NewTelemetryBuffer(telemetryCap),
		events: make([]kbridge.KEvent, eventsPerPoll),
	}
	a.interval.Store(int64(cfg.ReportInterval))
	var next slog.Handler // the process logger needs the drone's id; shipped records carry it already
	if base != nil {
		next = base.Handler().WithAttrs([]slog.Attr{slog.String("drone_id", cfg.DroneID)})
	}
	a.log = slog.New(&logHandler{
		sink: func(level contracts.Level, msg string) { a.q.Offer(a.enr.Agent(a.clk.Now(), level, msg)) },
		next: next,
		min:  minShippedLevel,
	})
	cfg.Shipper.Log = a.log
	a.ship = shipper.New(cfg.Shipper)
	return a
}

// Logger is the agent's logger: lines written to it ship to the server as source=agent records.
func (a *Agent) Logger() *slog.Logger { return a.log }

// Run drives the agent until ctx ends: one goroutine polls kernel events and samples telemetry,
// one long-polls for commands and executes them (if CommandsURL is set), and this one flushes
// batches. Whatever is still queued at shutdown is discarded.
func (a *Agent) Run(ctx context.Context) {
	var wg sync.WaitGroup
	if a.cfg.CommandsURL != "" {
		wg.Go(func() { a.runCommands(ctx) })
	}
	wg.Go(func() {
		tick := time.NewTicker(a.cfg.PollEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				a.Poll(a.clk.Now())
			}
		}
	})

	tick := time.NewTicker(a.cfg.FlushEvery)
	defer tick.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-tick.C:
			a.Flush(ctx)
		}
	}
	wg.Wait()
}

// Poll reads the waiting kernel events, enriches them into the queue, and samples telemetry
// when it is due or its interval has just changed. It never blocks. Call it from one goroutine.
//
// The kernel numbers each device's events, so a jump in seq means events were lost on the way:
// kmod's socket buffer was full, the source's buffer was full, or the connection was down. Poll
// adds up the gaps and logs them as one WARN. A seq that goes backwards means kmod restarted,
// and counting starts again from there.
func (a *Agent) Poll(now time.Time) {
	var lost uint64
	for range readsPerPoll {
		n := a.src.Read(now, a.events)
		for _, ev := range a.events[:n] {
			if a.lastKSeq != 0 && ev.Seq > a.lastKSeq {
				lost += uint64(ev.Seq - a.lastKSeq - 1)
			}
			a.lastKSeq = ev.Seq
			a.q.Offer(a.enr.Kernel(ev))
		}
		if n < len(a.events) {
			break
		}
	}
	if lost > 0 {
		a.log.Warn(fmt.Sprintf("kernel events lost: %d", lost))
	}
	// A new interval takes effect at once, with a frame that announces it: the server sizes the
	// drone's offline window from the latest frame's interval, so a longer one must reach the
	// server before the old window runs out.
	iv := time.Duration(a.interval.Load())
	if a.lastTel.IsZero() || iv != a.lastIv || now.Sub(a.lastTel) >= iv {
		a.lastTel, a.lastIv = now, iv
		a.telSeq++
		f := a.env.Telemetry(now)
		f.Seq, f.TS, f.ReportingIntervalMS = a.telSeq, now.UTC(), int(iv/time.Millisecond)
		a.tel.Push(f)
	}
}

// Flush sends the queued records, one batch at a time, and returns when nothing is left to send
// or ctx ends. Each batch is retried until the server accepts it (see shipper.Send), so at most
// one batch is in flight. Call it from one goroutine.
func (a *Agent) Flush(ctx context.Context) {
	for ctx.Err() == nil {
		b, more := a.assemble(a.clk.Now())
		if b == nil {
			return
		}
		_ = a.ship.Send(ctx, b) // a rejected batch is logged by the shipper; ctx errors end the loop
		if !more {
			return
		}
	}
}

// assemble builds the next batch: telemetry frames newest first (see below), then logs with the
// high lane first (up to 500), then the drop report if one is due. It returns nil when there is
// nothing to send, and says whether anything is left over for another batch.
//
// Newest first matters after an outage. When frames have piled up, the newest one goes first,
// alone, so the server's state catches up at once. The older ones follow as backfill, the
// newest 100 of them per batch, and the server stores them as history: they are stale, older
// than the state. So the server receives frames out of order whenever an outage leaves a backlog.
func (a *Agent) assemble(now time.Time) (b *contracts.IngestBatch, more bool) {
	n := contracts.MaxFramesPerBatch
	if newest, held := a.tel.Peek(); held > 1 && newest > a.newestSent {
		n = 1
	}
	frames := a.tel.TakeNewest(n)
	if len(frames) > 0 {
		a.newestSent = max(a.newestSent, frames[len(frames)-1].Seq)
	}
	logs := a.q.Drain(maxLogsPerBatch)

	// The drop report goes straight into the batch, not through the queue. Queued, it would be
	// shed exactly when the queue is full, which is when it matters most.
	if r, ok := a.dropReport(now); ok {
		logs = append(logs, r)
	}
	if len(frames) == 0 && len(logs) == 0 {
		return nil, false
	}

	high, normal := a.q.Len()
	return &contracts.IngestBatch{
		BatchID:   uuid.Must(uuid.NewV7()).String(),
		DroneID:   a.cfg.DroneID,
		BootID:    a.cfg.BootID,
		SentAt:    now.UTC(),
		Telemetry: frames,
		Logs:      logs,
	}, high+normal > 0 || a.tel.Len() > 0
}

// dropReport returns one agent record that counts what was dropped since the last report. It
// returns one only when something was dropped, and at most one every dropReportEvery; the counts
// are cumulative, so a report that waits loses nothing. The record is CRITICAL when ERROR or
// CRITICAL records were lost (a full high lane, the documented last resort), and WARN otherwise.
func (a *Agent) dropReport(now time.Time) (contracts.LogRecord, bool) {
	if a.lastDropReport.IsZero() {
		a.lastDropReport = now // the first window starts now
	} else if now.Sub(a.lastDropReport) < dropReportEvery {
		return contracts.LogRecord{}, false
	}
	cur := dropCounts{levels: a.q.Stats().Dropped, telemetry: a.tel.Dropped()}
	if cur == a.reported {
		return contracts.LogRecord{}, false
	}
	d := func(i int) uint64 { return cur.levels[i] - a.reported.levels[i] }
	level := contracts.LevelWarn
	if d(3)+d(4) > 0 {
		level = contracts.LevelCritical
	}
	msg := fmt.Sprintf("agent dropped records under backpressure debug=%d info=%d warn=%d error=%d critical=%d telemetry=%d",
		d(0), d(1), d(2), d(3), d(4), cur.telemetry-a.reported.telemetry)
	a.reported, a.lastDropReport = cur, now
	return a.enr.Agent(now, level, msg), true
}

// Stats is a snapshot of the agent's counters, for tests. The same drop counts also reach the
// server, as the drop report.
type Stats struct {
	Queue            queue.Stats
	HighQueued       int
	NormalQueued     int
	TelemetryQueued  int
	TelemetryDropped uint64
	Shipper          shipper.Stats
}

func (a *Agent) Stats() Stats {
	high, normal := a.q.Len()
	return Stats{
		Queue: a.q.Stats(), HighQueued: high, NormalQueued: normal,
		TelemetryQueued: a.tel.Len(), TelemetryDropped: a.tel.Dropped(), Shipper: a.ship.Stats(),
	}
}
