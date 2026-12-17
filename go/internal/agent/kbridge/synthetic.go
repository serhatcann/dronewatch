package kbridge

import (
	"math/rand/v2"
	"time"
)

// sample is an event SyntheticSource can emit, with its relative weight.
type sample struct {
	weight int
	level  KLevel
	code   int32
	msg    string
}

var samples = []sample{
	{45, KLvlDebug, 0, "imu: gyro drift 12 mdeg/s"},
	{25, KLvlInfo, 0, "radio: link quality 91%"},
	{15, KLvlNotice, 0, "gps: 11 satellites in view"},
	{10, KLvlWarning, 0, "thermal: motor2 78C, approaching trip point"},
	{4, KLvlErr, -5, "esc2: overcurrent trip, retry 1"},
	{1, KLvlCrit, -110, "flightctl: watchdog timeout, entering failsafe"},
}

// SyntheticSource generates kernel events for one device at a steady average rate, in pure Go,
// for tests that run without the C emulator (kmod). Not safe for concurrent use.
type SyntheticSource struct {
	rng   *rand.Rand
	rate  float64 // events per second
	last  time.Time
	carry float64 // fraction of an event owed from earlier calls
	seq   uint32
}

func NewSyntheticSource(seed uint64, rate float64) *SyntheticSource {
	return &SyntheticSource{rng: rand.New(rand.NewPCG(seed, 0)), rate: rate}
}

// Read writes the events due since the previous call into dst and returns how many. The first
// call returns 0. Events beyond len(dst) are dropped, as a full kernel socket buffer would drop them.
func (s *SyntheticSource) Read(now time.Time, dst []KEvent) int {
	if s.last.IsZero() || !now.After(s.last) {
		if s.last.IsZero() {
			s.last = now
		}
		return 0
	}
	s.carry += now.Sub(s.last).Seconds() * s.rate
	s.last = now
	due := int(s.carry)
	s.carry -= float64(due)

	n := min(due, len(dst))
	for i := range n {
		s.seq++
		e := s.pick()
		dst[i] = KEvent{
			TimestampNS: uint64(now.UnixNano()),
			FlowID:      s.rng.Uint64(),
			Seq:         s.seq,
			ErrorCode:   e.code,
			Level:       e.level,
			Message:     e.msg,
		}
	}
	return n
}

func (s *SyntheticSource) pick() sample {
	r := s.rng.IntN(100) // the weights add up to 100
	for _, e := range samples {
		if r < e.weight {
			return e
		}
		r -= e.weight
	}
	return samples[0]
}
