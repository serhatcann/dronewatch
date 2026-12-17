package kbridge

import (
	"testing"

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
