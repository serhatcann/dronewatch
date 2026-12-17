package agent

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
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
	eventsPerPoll   = 256 // kernel events read per poll; more are lost at the source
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

	ReportInterval time.Duration // how often telemetry is sampled; default 2 s
	PollEvery      time.Duration // how often kernel events are read; default 250 ms
	FlushEvery     time.Duration // how often a batch is sent when nothing is backlogged; default 1 s

	Queue   queue.Config   // default: high lane 512, normal lane 256
	Shipper shipper.Config // transport settings; Log is filled in by the agent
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

	// Owned by the polling goroutine.
	events         []kbridge.KEvent
	telSeq         uint64
	lastTel        time.Time
	lastDropReport time.Time
	reported       dropCounts

	// Owned by the flushing goroutine.
	lossReported uint64 // high-lane evictions already announced in a "log loss" record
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
// and this one flushes batches. Whatever is still queued at shutdown is discarded.
func (a *Agent) Run(ctx context.Context) {
	var wg sync.WaitGroup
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

// Poll reads the kernel events due at now, enriches them into the queue, samples telemetry when
// it is due, and reports drops. It never blocks. Call it from one goroutine.
func (a *Agent) Poll(now time.Time) {
	n := a.src.Read(now, a.events)
	for _, ev := range a.events[:n] {
		a.q.Offer(a.enr.Kernel(ev))
	}
	if a.lastTel.IsZero() || now.Sub(a.lastTel) >= a.cfg.ReportInterval {
		a.lastTel = now
		a.telSeq++
		f := a.env.Telemetry(now)
		f.Seq, f.TS, f.ReportingIntervalMS = a.telSeq, now.UTC(), int(a.cfg.ReportInterval/time.Millisecond)
		a.tel.Push(f)
	}
	a.reportDrops(now)
}

// reportDrops writes one WARN line when records were dropped since the last report, and at most
// one every DropReportEvery. Only DEBUG-level noise is normally shed, so a line that names ERROR
// or CRITICAL is the one to look at.
func (a *Agent) reportDrops(now time.Time) {
	if !a.lastDropReport.IsZero() && now.Sub(a.lastDropReport) < dropReportEvery {
		return
	}
	cur := dropCounts{levels: a.q.Stats().Dropped, telemetry: a.tel.Dropped()}
	if a.lastDropReport.IsZero() {
		a.lastDropReport = now
	}
	if cur == a.reported {
		return
	}
	d := func(i int) uint64 { return cur.levels[i] - a.reported.levels[i] }
	a.lastDropReport = now
	a.log.Warn("agent dropped records under backpressure",
		"debug", d(0), "info", d(1), "warn", d(2), "error", d(3), "critical", d(4),
		"telemetry", cur.telemetry-a.reported.telemetry)
	a.reported = cur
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

// assemble builds the next batch: the newest telemetry frames (up to 100), then logs with the
// high lane first (up to 500). It returns nil when there is nothing to send, and says whether
// anything is left over for another batch.
//
// Newest-first matters after an outage: the first batch carries the latest state, so the server
// recovers at once, and the older frames follow in later batches as history (§3.6 treats them
// as stale).
func (a *Agent) assemble(now time.Time) (b *contracts.IngestBatch, more bool) {
	frames := a.tel.TakeNewest(contracts.MaxFramesPerBatch)
	logs := a.q.Drain(maxLogsPerBatch)

	// If high-priority records were evicted since the last batch, say so with a CRITICAL "log
	// loss" record. It goes straight into the batch, not through the queue, so announcing a loss
	// can't evict anything else.
	if evicted := a.q.Stats().Evicted; evicted > a.lossReported {
		logs = append(logs, a.enr.Agent(now, contracts.LevelCritical, lossMessage(evicted-a.lossReported)))
		a.lossReported = evicted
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

// lossMessage is the text of the synthetic CRITICAL record that announces high-priority loss.
func lossMessage(n uint64) string {
	return fmt.Sprintf("log loss: %d ERROR/CRITICAL records were dropped from the agent queue", n)
}

// Stats is a snapshot of the agent's counters, for tests and for the simulator's /sim/stats.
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
