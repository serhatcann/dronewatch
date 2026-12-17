package kbridge

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The bytes come from kmod/src/kevent_dump.c, compiled against the real C headers
// (`make kmod-golden`). If the C structs and this decoder ever disagree, this test fails.
func TestDecodeGoldenFrames(t *testing.T) {
	b, err := os.ReadFile("testdata/kevents.golden.bin")
	if err != nil {
		t.Fatal(err)
	}
	type frame struct {
		device uint32
		ev     KEvent
	}
	want := []frame{
		{0, KEvent{TimestampNS: 0x0123456789abcdef, FlowID: 0xfedcba9876543210, Seq: 1, ErrorCode: 0, Level: KLvlDebug,
			Message: "imu: gyro drift 12 mdeg/s"}},
		{41, KEvent{TimestampNS: 1797415201734000000, FlowID: 0xa1b2c3d4, Seq: 99812, ErrorCode: -5, Level: KLvlErr,
			Message: "esc2: overcurrent trip, retry 1"}},
		{math.MaxUint32 - 1, KEvent{TimestampNS: math.MaxUint64, FlowID: 0x8000000000000001, Seq: math.MaxUint32,
			ErrorCode: math.MinInt32, Level: KLvlEmerg, Message: strings.Repeat("x", 95)}},
	}
	if len(b) != len(want)*frameSize {
		t.Fatalf("golden file is %d bytes; want %d frames of %d", len(b), len(want), frameSize)
	}
	for i, w := range want {
		dev, ev := decodeFrame(b[i*frameSize:])
		if dev != w.device || ev != w.ev {
			t.Errorf("frame %d:\n got device %d %+v\nwant device %d %+v", i, dev, ev, w.device, w.ev)
		}
	}
}

// fakeKmod listens where kmod would, so the tests run without the C binary.
type fakeKmod struct {
	t    *testing.T
	path string
	l    *net.UnixListener
}

func newFakeKmod(t *testing.T) *fakeKmod {
	k := &fakeKmod{t: t, path: filepath.Join(t.TempDir(), "kmod.sock")}
	k.listen()
	return k
}

func (k *fakeKmod) listen() {
	l, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: k.path, Net: "unixpacket"})
	if err != nil {
		k.t.Fatal(err)
	}
	k.l = l
	k.t.Cleanup(func() { _ = l.Close() })
}

// accept waits for the agent to connect and reads the n kctl messages it sends first.
func (k *fakeKmod) accept(n int) (*net.UnixConn, []Mode) {
	k.t.Helper()
	_ = k.l.SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := k.l.AcceptUnix()
	if err != nil {
		k.t.Fatalf("accept: %v", err)
	}
	k.t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var modes []Mode
	buf := make([]byte, 64)
	for i := range n {
		m, err := conn.Read(buf)
		if err != nil || m != ctlSize {
			k.t.Fatalf("kctl %d: %d bytes, %v", i, m, err)
		}
		if dev := binary.LittleEndian.Uint32(buf); dev != uint32(i) {
			k.t.Fatalf("kctl %d is for device %d", i, dev)
		}
		modes = append(modes, Mode(binary.LittleEndian.Uint32(buf[4:])))
	}
	return conn, modes
}

// send writes one kframe, encoded the way kmod lays it out.
func send(t *testing.T, conn *net.UnixConn, device uint32, ev KEvent) {
	t.Helper()
	b := make([]byte, frameSize)
	le := binary.LittleEndian
	le.PutUint32(b[0:], device)
	k := b[8:]
	le.PutUint64(k[0:], ev.TimestampNS)
	le.PutUint64(k[8:], ev.FlowID)
	le.PutUint32(k[16:], ev.Seq)
	le.PutUint32(k[20:], uint32(ev.ErrorCode))
	k[24] = byte(ev.Level)
	copy(k[32:127], ev.Message)
	if _, err := conn.Write(b); err != nil {
		t.Fatal(err)
	}
}

// startSocket runs a Socket until the test ends, and checks that Run returns then.
func startSocket(t *testing.T, path string, modes []Mode) *Socket {
	s := NewSocket(path, modes, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run didn't return after its context ended")
		}
	})
	return s
}

// readUntil polls src until it has returned n events in all, or fails after a deadline.
func readUntil(t *testing.T, src Source, n int) []KEvent {
	t.Helper()
	var got []KEvent
	buf := make([]KEvent, 16)
	deadline := time.Now().Add(5 * time.Second)
	for len(got) < n {
		if time.Now().After(deadline) {
			t.Fatalf("read %d events; want %d", len(got), n)
		}
		k := src.Read(time.Time{}, buf)
		got = append(got, buf[:k]...)
		if k == 0 {
			time.Sleep(2 * time.Millisecond)
		}
	}
	return got
}

func TestSocketSendsModesAndRoutesEventsByDevice(t *testing.T) {
	k := newFakeKmod(t)
	s := startSocket(t, k.path, []Mode{ModeNominal, ModeAnomalous, ModeBurst})
	conn, modes := k.accept(3)
	if len(modes) != 3 || modes[0] != ModeNominal || modes[1] != ModeAnomalous || modes[2] != ModeBurst {
		t.Fatalf("modes = %v", modes)
	}

	e1 := KEvent{TimestampNS: 1, FlowID: 0xabc, Seq: 1, ErrorCode: -5, Level: KLvlErr, Message: "esc2: overcurrent trip"}
	e2 := KEvent{TimestampNS: 2, Seq: 1, Level: KLvlDebug, Message: "imu: raw sample 7"}
	e3 := KEvent{TimestampNS: 3, Seq: 2, Level: KLvlDebug, Message: "imu: raw sample 8"}
	send(t, conn, 2, e2)
	send(t, conn, 9, e1) // no such device: ignored
	if _, err := conn.Write([]byte("not a kframe")); err != nil {
		t.Fatal(err)
	}
	send(t, conn, 0, e1)
	send(t, conn, 2, e3)

	if got := readUntil(t, s.Source(0), 1); got[0] != e1 {
		t.Errorf("device 0 got %+v; want %+v", got, e1)
	}
	if got := readUntil(t, s.Source(2), 2); got[0] != e2 || got[1] != e3 {
		t.Errorf("device 2 got %+v; want its two events in order", got)
	}
	if n := s.Source(1).Read(time.Time{}, make([]KEvent, 4)); n != 0 {
		t.Errorf("device 1 got %d events; want none", n)
	}
}

// The reader never blocks on a slow agent: once a device's buffer is full, its events are
// dropped and counted, and the agent later sees the loss as a gap in seq.
func TestSocketDropsWhenADeviceBufferIsFull(t *testing.T) {
	k := newFakeKmod(t)
	s := startSocket(t, k.path, []Mode{ModeNominal})
	conn, _ := k.accept(1)

	total := bufferFor(ModeNominal) + 36
	for i := range total {
		send(t, conn, 0, KEvent{Seq: uint32(i + 1)})
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.Source(0).Dropped() < 36 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if d := s.Source(0).Dropped(); d != 36 {
		t.Fatalf("dropped %d; want 36", d)
	}

	buf := make([]KEvent, total)
	n := s.Source(0).Read(time.Time{}, buf)
	if n != bufferFor(ModeNominal) || buf[0].Seq != 1 || buf[n-1].Seq != uint32(n) {
		t.Fatalf("read %d events, seq %d..%d; want the first %d", n, buf[0].Seq, buf[n-1].Seq, bufferFor(ModeNominal))
	}
	send(t, conn, 0, KEvent{Seq: uint32(total + 1)}) // there is room again
	if got := readUntil(t, s.Source(0), 1); got[0].Seq != uint32(total+1) {
		t.Errorf("next event has seq %d; want %d (a gap after %d)", got[0].Seq, total+1, n)
	}
}

// kmod restarting: the connection drops, the socket file is replaced, and the agent redials
// and sends every mode again before reading events.
func TestSocketReconnectsAndResendsModes(t *testing.T) {
	k := newFakeKmod(t)
	modes := []Mode{ModeSilent, ModeBurst}
	s := startSocket(t, k.path, modes)
	conn, got := k.accept(2)
	if got[0] != ModeSilent || got[1] != ModeBurst {
		t.Fatalf("first modes = %v", got)
	}
	send(t, conn, 1, KEvent{Seq: 1, Message: "before"})
	readUntil(t, s.Source(1), 1)

	_ = conn.Close()
	_ = k.l.Close() // removes the socket file, as kmod does on exit
	k.listen()

	conn, got = k.accept(2)
	if got[0] != ModeSilent || got[1] != ModeBurst {
		t.Fatalf("modes after reconnect = %v", got)
	}
	send(t, conn, 1, KEvent{Seq: 1, Message: "after"})
	if ev := readUntil(t, s.Source(1), 1); ev[0].Message != "after" {
		t.Errorf("after reconnect got %+v", ev)
	}
}
