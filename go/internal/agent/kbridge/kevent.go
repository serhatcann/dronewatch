// Package kbridge brings kernel events into the agent. KEvent mirrors struct kevent in
// kmod/include/kevent.h (§3.1). Phase 1 generates events in Go (SyntheticSource); Phase 2 reads
// them from the C emulator's shared-memory ring.
package kbridge

import "dronewatch/internal/contracts"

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
