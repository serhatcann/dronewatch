package agent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"dronewatch/internal/contracts"
)

// LevelCritical is the slog level that maps to CRITICAL; slog itself stops at Error.
const LevelCritical = slog.LevelError + 4

// logHandler is a slog.Handler that copies the agent's own log lines into the log pipeline as
// source=agent records, and optionally also passes them on to another handler (the process's
// stdout logger). It formats the message and its attributes as "msg key=value …".
//
// The sink must not block and must not log: it is the queue's Offer, which does neither. That
// keeps shipping errors from snowballing: a failed attempt logs one line, the line is queued
// like any other, and the shipper's backoff keeps the rate of such lines low.
type logHandler struct {
	sink  func(level contracts.Level, msg string)
	next  slog.Handler // may be nil
	min   slog.Level   // lowest level that is shipped
	attrs string       // pre-formatted " key=value" pairs from WithAttrs
}

func (h *logHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= h.min || (h.next != nil && h.next.Enabled(ctx, l))
}

func (h *logHandler) Handle(ctx context.Context, r slog.Record) error {
	var err error
	if h.next != nil && h.next.Enabled(ctx, r.Level) {
		err = h.next.Handle(ctx, r)
	}
	if r.Level < h.min {
		return err
	}
	var b strings.Builder
	b.WriteString(r.Message)
	b.WriteString(h.attrs)
	r.Attrs(func(a slog.Attr) bool {
		writeAttr(&b, a)
		return true
	})
	h.sink(slogLevel(r.Level), b.String())
	return err
}

func (h *logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	var b strings.Builder
	b.WriteString(h.attrs)
	for _, a := range attrs {
		writeAttr(&b, a)
	}
	c := *h
	c.attrs = b.String()
	if h.next != nil {
		c.next = h.next.WithAttrs(attrs)
	}
	return &c
}

// WithGroup is passed on to the process logger only: shipped messages write keys without groups.
func (h *logHandler) WithGroup(name string) slog.Handler {
	c := *h
	if h.next != nil {
		c.next = h.next.WithGroup(name)
	}
	return &c
}

func writeAttr(b *strings.Builder, a slog.Attr) {
	fmt.Fprintf(b, " %s=%v", a.Key, a.Value.Resolve())
}

func slogLevel(l slog.Level) contracts.Level {
	switch {
	case l >= LevelCritical:
		return contracts.LevelCritical
	case l >= slog.LevelError:
		return contracts.LevelError
	case l >= slog.LevelWarn:
		return contracts.LevelWarn
	case l >= slog.LevelInfo:
		return contracts.LevelInfo
	default:
		return contracts.LevelDebug
	}
}
