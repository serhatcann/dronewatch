// Command dronesim runs a fleet of simulated drones against the server.
//
// Each of SIM_DRONES drones (default 1,000) runs the real agent (internal/agent) on a flight
// model (sim.Drone), with its kernel events from the C emulator (kmod). One connection to kmod's
// socket serves the whole fleet: drone drn-(n+1) is device n. SIM_MIX sets each drone's scenario
// by its index; drn-0001 … drn-0004 are always the demo drones (nominal, anomalous, flaky, burst).
//
// Environment: SERVER_URL (default http://server:8080), SIM_DRONES, SIM_MIX, SIM_SEED,
// LOG_LEVEL, and the queue sizes AGENT_HIGH_CAP and AGENT_NORMAL_CAP.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"dronewatch/internal/agent"
	"dronewatch/internal/agent/kbridge"
	"dronewatch/internal/agent/queue"
	"dronewatch/internal/agent/shipper"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/platform/config"
	"dronewatch/internal/sim"
)

func main() {
	log := config.Logger()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, log); err != nil {
		log.Error("dronesim failed", "err", err)
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	n, err := config.Int("SIM_DRONES", 1000)
	if err != nil {
		return err
	}
	// drn-9001 and up are reserved for the seed's never-simulated, offline drones (Phase 9).
	if n < 1 || n > 9000 {
		return errors.New("SIM_DRONES must be between 1 and 9000")
	}
	mixSpec := config.String("SIM_MIX", defaultMix)
	mix, err := sim.ParseMix(mixSpec)
	if err != nil {
		return err
	}
	seed, err := config.Int("SIM_SEED", 42)
	if err != nil {
		return err
	}
	highCap, err := config.Int("AGENT_HIGH_CAP", 0) // 0: the agent's default
	if err != nil {
		return err
	}
	normalCap, err := config.Int("AGENT_NORMAL_CAP", 0)
	if err != nil {
		return err
	}
	server := config.String("SERVER_URL", "http://server:8080")
	url := server + "/v1/ingest"

	scenarios := make([]sim.Scenario, n)
	modes := make([]kbridge.Mode, n)
	for i := range n {
		scenarios[i] = mix.For(i + 1)
		modes[i] = scenarios[i].KernelMode()
	}
	kmod := kbridge.NewSocket(kmodSocket, modes, log)

	// One transport, and so one connection pool, for the whole fleet. A flaky drone wraps it in
	// its own ChaosTransport.
	transport := shipper.NewTransport(n)
	shared := &http.Client{Transport: transport}
	rng := rand.New(rand.NewPCG(uint64(seed), 1))

	var wg sync.WaitGroup
	wg.Go(func() { kmod.Run(ctx) })
	for i := range n {
		client := shared
		if scenarios[i] == sim.Flaky {
			chaos := sim.NewChaosTransport(transport, clock.Real{}, rand.New(rand.NewPCG(uint64(seed), uint64(i+1))))
			client = &http.Client{Transport: chaos}
		}
		a := agent.New(agent.Config{
			DroneID:        fmt.Sprintf("drn-%04d", i+1),
			BootID:         uuid.Must(uuid.NewV7()).String(), // a new run on every start
			FirmwareVer:    firmwareVer,
			ReportInterval: reportInterval,
			Queue:          queue.Config{HighCap: highCap, NormalCap: normalCap},
			Shipper:        shipper.Config{URL: url, Client: client},
			CommandsURL:    server + "/v1/agent/commands",
		}, kmod.Source(i), sim.NewDrone(uint64(seed), i+1, scenarios[i] == sim.Anomalous), clock.Real{}, log)

		// Start each drone at a random point in its first reporting interval. Every timer of an
		// agent runs from its start, so the fleet's requests stay spread out, not in lockstep.
		delay := time.Duration(rng.Int64N(int64(reportInterval)))
		wg.Go(func() {
			t := time.NewTimer(delay)
			defer t.Stop()
			select {
			case <-ctx.Done():
			case <-t.C:
				a.Run(ctx)
			}
		})
	}
	log.Info("dronesim running", "drones", n, "mix", mixSpec, "server", url)
	wg.Wait()
	return nil
}
