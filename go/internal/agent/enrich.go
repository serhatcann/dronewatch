package agent

import (
	"strconv"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"dronewatch/internal/agent/kbridge"
	"dronewatch/internal/contracts"
)

// maxMessage bounds one log message (bytes). Kernel messages are at most 95; this stops an agent
// log line with a long error text from bloating a batch.
const maxMessage = 256

// Enricher turns raw events into the self-contained log records the server ingests: it adds the
// drone's identity, position and firmware, and numbers each record with the run's log seq. That
// (drone_id, boot_id, seq) is the idempotency key, so it is assigned once, here, and travels
// unchanged through every retry. Safe for concurrent use.
type Enricher struct {
	droneID, bootID, firmware string
	env                       Env
	seq                       atomic.Uint64
}

func NewEnricher(droneID, bootID, firmware string, env Env) *Enricher {
	return &Enricher{droneID: droneID, bootID: bootID, firmware: firmware, env: env}
}

// Kernel enriches one kernel event, keeping the kernel's own sequence, flow and error code.
func (e *Enricher) Kernel(ev kbridge.KEvent) contracts.LogRecord {
	kseq := ev.Seq
	r := e.base(time.Unix(0, int64(ev.TimestampNS)).UTC(), ev.Level.Severity(), ev.Message)
	r.Source = contracts.SourceKernel
	r.ErrorCode = ev.ErrorCode
	r.FlowID = strconv.FormatUint(ev.FlowID, 16)
	r.KernelSeq = &kseq
	return r
}

// Agent enriches one of the agent's own log lines.
func (e *Enricher) Agent(ts time.Time, level contracts.Level, msg string) contracts.LogRecord {
	r := e.base(ts.UTC(), level, msg)
	r.Source = contracts.SourceAgent
	return r
}

func (e *Enricher) base(ts time.Time, level contracts.Level, msg string) contracts.LogRecord {
	loc := e.env.Location()
	return contracts.LogRecord{
		DroneID:     e.droneID,
		BootID:      e.bootID,
		Seq:         e.seq.Add(1),
		TS:          ts,
		Level:       level,
		Message:     truncate(msg, maxMessage),
		Location:    &loc,
		FirmwareVer: e.firmware,
	}
}

// truncate cuts s to at most n bytes without splitting a UTF-8 character.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
