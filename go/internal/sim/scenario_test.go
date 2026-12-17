package sim

import (
	"testing"

	"dronewatch/internal/agent/kbridge"
)

func TestMixAssignsScenariosByIndex(t *testing.T) {
	m, err := ParseMix("nominal:85, anomalous:10 ,flaky:5")
	if err != nil {
		t.Fatal(err)
	}
	// The demo drones, whatever the mix.
	for i, want := range []Scenario{Nominal, Anomalous, Flaky, Burst} {
		if got := m.For(i + 1); got != want {
			t.Errorf("drn-%04d is %s; want %s", i+1, got, want)
		}
	}
	// Over 1,000 drones: 850/100/50, except that the demo drones drn-0002..0004 replace three nominal ones.
	count := map[Scenario]int{}
	for i := 1; i <= 1000; i++ {
		count[m.For(i)]++
	}
	want := map[Scenario]int{Nominal: 847, Anomalous: 101, Flaky: 51, Burst: 1}
	for sc, n := range want {
		if count[sc] != n {
			t.Errorf("%s: %d drones; want %d (all: %v)", sc, count[sc], n, count)
		}
	}
	if m.For(86) != Anomalous || m.For(96) != Flaky || m.For(101) != Nominal {
		t.Errorf("drones 86, 96, 101 are %s, %s, %s", m.For(86), m.For(96), m.For(101))
	}
}

func TestParseMixRejectsBadInput(t *testing.T) {
	for _, s := range []string{"", "nominal", "nominal:x", "nominal:-1", "rogue:5", "nominal:0"} {
		if _, err := ParseMix(s); err == nil {
			t.Errorf("ParseMix(%q) accepted it", s)
		}
	}
	if m, err := ParseMix("burst:1"); err != nil || m.For(5) != Burst {
		t.Errorf("burst:1 = %v, %v", m, err)
	}
}

func TestScenarioKernelModes(t *testing.T) {
	want := map[Scenario]kbridge.Mode{
		Nominal: kbridge.ModeNominal, Anomalous: kbridge.ModeAnomalous,
		Flaky: kbridge.ModeNominal, Burst: kbridge.ModeBurst,
	}
	for sc, m := range want {
		if got := sc.KernelMode(); got != m {
			t.Errorf("%s: mode %d; want %d", sc, got, m)
		}
	}
}
