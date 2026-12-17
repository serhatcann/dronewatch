package kbridge

import (
	"testing"
	"time"

	"dronewatch/internal/contracts"
)

func TestSeverityMapping(t *testing.T) {
	want := map[KLevel]contracts.Level{
		KLvlEmerg: contracts.LevelCritical, KLvlAlert: contracts.LevelCritical, KLvlCrit: contracts.LevelCritical,
		KLvlErr: contracts.LevelError, KLvlWarning: contracts.LevelWarn,
		KLvlNotice: contracts.LevelInfo, KLvlInfo: contracts.LevelInfo, KLvlDebug: contracts.LevelDebug,
	}
	for k, w := range want {
		if got := k.Severity(); got != w {
			t.Errorf("KLevel(%d).Severity() = %s; want %s", k, got, w)
		}
	}
}

func TestSyntheticSourceRate(t *testing.T) {
	start := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	src := NewSyntheticSource(7, 10) // 10 events/s
	buf := make([]KEvent, 256)

	if n := src.Read(start, buf); n != 0 {
		t.Fatalf("first Read returned %d; want 0", n)
	}
	n := src.Read(start.Add(2*time.Second), buf)
	if n != 20 {
		t.Fatalf("2 s at 10 events/s gave %d events; want 20", n)
	}
	for i, ev := range buf[:n] {
		if ev.Seq != uint32(i+1) {
			t.Errorf("event %d: %+v", i, ev)
		}
	}
}
