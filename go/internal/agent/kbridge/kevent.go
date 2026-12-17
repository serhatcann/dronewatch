// Package kbridge brings kernel events into the agent. KEvent mirrors struct kevent in
// kmod/include/kevent.h (§3.1). Socket reads them from the C emulator (kmod) over its Unix
// socket; SyntheticSource generates them in Go, for tests that run without kmod.
package kbridge

import (
	"time"

	"dronewatch/internal/contracts"
)

// Source is where an agent gets one device's kernel events. SocketSource reads them from kmod;
// SyntheticSource generates them in Go. The agent depends only on this interface.
type Source interface {
	// Read writes the events that arrived since the previous call into dst and returns how
	// many. It never blocks, and it is called from one goroutine. Read returns fewer than
	// len(dst) once nothing more is waiting.
	Read(now time.Time, dst []KEvent) int
}

var _ Source = (*SyntheticSource)(nil)

// KLevel is a printk-style level (KLVL_* in kevent.h); lower is more severe.
type KLevel uint8

const (
	KLvlEmerg KLevel = iota
	KLvlAlert
	KLvlCrit
	KLvlErr
	KLvlWarning
	KLvlNotice
	KLvlInfo
	KLvlDebug
)

// KEvent is one kernel event, field for field with struct kevent.
type KEvent struct {
	TimestampNS uint64
	FlowID      uint64
	Seq         uint32
	ErrorCode   int32
	Level       KLevel
	Message     string
}

// Severity maps a kernel level onto the five agent levels (§3.1).
func (l KLevel) Severity() contracts.Level {
	switch l {
	case KLvlEmerg, KLvlAlert, KLvlCrit:
		return contracts.LevelCritical
	case KLvlErr:
		return contracts.LevelError
	case KLvlWarning:
		return contracts.LevelWarn
	case KLvlNotice, KLvlInfo:
		return contracts.LevelInfo
	default:
		return contracts.LevelDebug
	}
}
