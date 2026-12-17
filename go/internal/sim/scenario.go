// Package sim is the simulator's model of a drone: how it flies (Drone), which scenario it plays
// (Scenario, Mix), and, for flaky drones, how its network misbehaves (ChaosTransport). The
// agent it runs is the real one, from internal/agent.
package sim

import (
	"fmt"
	"strconv"
	"strings"

	"dronewatch/internal/agent/kbridge"
)

// Scenario is how one simulated drone behaves. It is chosen at start and never changes.
type Scenario string

const (
	Nominal   Scenario = "nominal"   // healthy telemetry, sparse kernel logs
	Anomalous Scenario = "anomalous" // periodic breaches that raise and resolve alerts
	Flaky     Scenario = "flaky"     // a misbehaving network (ChaosTransport)
	Burst     Scenario = "burst"     // a flood of kernel DEBUG lines, to demo shedding at the edge
)

// demoDrones are drn-0001 … drn-0004, fixed whatever the mix, so reviewers know where to look.
var demoDrones = [...]Scenario{Nominal, Anomalous, Flaky, Burst}

// KernelMode is the kmod mode the scenario sets for the drone's kernel device.
func (s Scenario) KernelMode() kbridge.Mode {
	switch s {
	case Anomalous:
		return kbridge.ModeAnomalous
	case Burst:
		return kbridge.ModeBurst
	default:
		return kbridge.ModeNominal
	}
}

// Mix is the share of each scenario in the fleet, laid out as one block of drones: "nominal:85,
// anomalous:10,flaky:5" is a block of 85 nominal, 10 anomalous and 5 flaky drones, repeated over
// the fleet.
type Mix []Scenario

// ParseMix reads a mix such as "nominal:85,anomalous:10,flaky:5".
func ParseMix(s string) (Mix, error) {
	var m Mix
	for part := range strings.SplitSeq(s, ",") {
		name, w, _ := strings.Cut(strings.TrimSpace(part), ":")
		sc := Scenario(name)
		n, err := strconv.Atoi(w)
		if err != nil || n < 0 || n > 1000 || sc != Nominal && sc != Anomalous && sc != Flaky && sc != Burst {
			return nil, fmt.Errorf("mix %q: want scenario:weight with a known scenario, got %q", s, part)
		}
		for range n {
			m = append(m, sc)
		}
	}
	if len(m) == 0 {
		return nil, fmt.Errorf("mix %q: the weights add up to 0", s)
	}
	return m, nil
}

// For returns the scenario of drone i, counting from 1 as in drn-0001: one of the four demo
// drones, or its place in the repeating block.
func (m Mix) For(i int) Scenario {
	if i >= 1 && i <= len(demoDrones) {
		return demoDrones[i-1]
	}
	return m[(i-1)%len(m)]
}
