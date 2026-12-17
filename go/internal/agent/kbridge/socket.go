package kbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net"
	"sync/atomic"
	"time"
)

// Mode is a device's kmod mode (KMODE_* in kmod/include/kproto.h).
type Mode uint32

const (
	ModeNominal Mode = iota
	ModeAnomalous
	ModeBurst
	ModeSilent
)

const (
	frameSize    = 136 // struct kframe: device, reserved, then struct kevent
	ctlSize      = 8   // struct kctl: device, mode
	minRedial    = 100 * time.Millisecond
	maxRedial    = 5 * time.Second
	writeTimeout = 5 * time.Second // for the modes sent after each connect
)

// Socket is the agent's end of kmod's socket (§3.1): one connection for the whole fleet. Run
// reads it in a single goroutine and hands each event to its device's SocketSource.
type Socket struct {
	path  string
	modes []Mode
	devs  []*SocketSource
	log   *slog.Logger
}

var _ Source = (*SocketSource)(nil)

// SocketSource is one device's events from the Socket. It implements Source.
//
// Its buffered channel is the whole buffer between the reader goroutine and the agent: the
// reader never blocks on it, and an event that doesn't fit is dropped and counted. Like every
// loss between kmod and the agent, the drop also shows up as a gap in the device's seq.
type SocketSource struct {
	ch      chan KEvent
	dropped atomic.Uint64
}

// NewSocket prepares a connection to kmod at path for len(modes) devices; device n is drone
// drn-(n+1) and runs in modes[n]. log receives connection errors. Call Run to connect.
func NewSocket(path string, modes []Mode, log *slog.Logger) *Socket {
	s := &Socket{path: path, modes: modes, log: log}
	for _, m := range modes {
		s.devs = append(s.devs, &SocketSource{ch: make(chan KEvent, bufferFor(m))})
	}
	return s
}

// bufferFor sizes a device's buffer to hold about half a second of its mode's events: the agent
// drains it every 250 ms, so it only fills when the agent falls behind. kmod emits about 0.3
// events/s per nominal device and 2,000/s per burst device.
func bufferFor(m Mode) int {
	if m == ModeBurst {
		return 1024
	}
	return 64
}

// Source returns device n's events.
func (s *Socket) Source(n int) *SocketSource { return s.devs[n] }

// Run connects to kmod, sends every device's mode, and reads events until ctx ends. When kmod
// isn't there yet, or the connection drops (kmod restarted), it redials with backoff and sends
// the modes again. Events kmod generates in the meantime are lost; the agent sees a gap in seq.
func (s *Socket) Run(ctx context.Context) {
	var d net.Dialer
	wait := minRedial
	for {
		conn, err := d.DialContext(ctx, "unixpacket", s.path)
		if err == nil {
			wait = minRedial
			err = s.serve(ctx, conn)
		}
		if ctx.Err() != nil {
			return
		}
		s.log.Warn("kmod connection failed; redialing", "path", s.path, "err", err, "in", wait.String())
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		wait = min(2*wait, maxRedial)
	}
}

// serve sends the modes, then reads one kframe per message until the connection fails.
func (s *Socket) serve(ctx context.Context, conn net.Conn) error {
	closeConn := func() { _ = conn.Close() } // a second Close only returns an error
	defer closeConn()
	stop := context.AfterFunc(ctx, closeConn) // unblocks Read when ctx ends
	defer stop()

	if err := s.sendModes(conn); err != nil {
		return err
	}
	s.log.Info("kmod connected", "path", s.path, "devices", len(s.devs))

	// One spare byte: SOCK_SEQPACKET truncates a longer message to the buffer, so anything that
	// isn't exactly a kframe reads as a different length and is skipped.
	buf := make([]byte, frameSize+1)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return fmt.Errorf("read kframe: %w", err)
		}
		if n != frameSize {
			continue
		}
		dev, ev := decodeFrame(buf)
		if uint64(dev) >= uint64(len(s.devs)) {
			continue
		}
		src := s.devs[dev]
		select {
		case src.ch <- ev:
		default:
			src.dropped.Add(1)
		}
	}
}

// sendModes sends one kctl per device. kmod drains them in its poll loop; the deadline only
// matters if kmod hangs.
func (s *Socket) sendModes(conn net.Conn) error {
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return fmt.Errorf("send modes: %w", err)
	}
	var msg [ctlSize]byte
	for i, m := range s.modes {
		binary.LittleEndian.PutUint32(msg[0:], uint32(i))
		binary.LittleEndian.PutUint32(msg[4:], uint32(m))
		if _, err := conn.Write(msg[:]); err != nil {
			return fmt.Errorf("send modes: %w", err)
		}
	}
	return nil
}

// decodeFrame decodes one kframe (kproto.h): little-endian, fixed offsets. b holds at least
// frameSize bytes. The message ends at its first NUL; kmod always writes one, and without it
// the whole 96-byte field is taken.
func decodeFrame(b []byte) (device uint32, ev KEvent) {
	le := binary.LittleEndian
	k := b[8:frameSize]
	msg := k[32:128]
	if i := bytes.IndexByte(msg, 0); i >= 0 {
		msg = msg[:i]
	}
	return le.Uint32(b[0:]), KEvent{
		TimestampNS: le.Uint64(k[0:]),
		FlowID:      le.Uint64(k[8:]),
		Seq:         le.Uint32(k[16:]),
		ErrorCode:   int32(le.Uint32(k[20:])),
		Level:       KLevel(k[24]),
		Message:     string(msg),
	}
}

// Read moves the buffered events into dst, without blocking, and returns how many. Events that
// don't fit stay buffered for the next call.
func (s *SocketSource) Read(_ time.Time, dst []KEvent) int {
	for n := range dst {
		select {
		case dst[n] = <-s.ch:
		default:
			return n
		}
	}
	return len(dst)
}

// Dropped counts the events lost because this device's buffer was full.
func (s *SocketSource) Dropped() uint64 { return s.dropped.Load() }
