// Command dronesim runs a fleet of simulated drones against the server.
//
// SIM_DRONES drones (default 5) each run a real agent (internal/agent): kernel events from the
// C emulator (kmod) and constant telemetry go through the enricher and the priority queues, and
// the shipper posts them to /v1/ingest, retrying until the server accepts them. One connection
// to kmod's socket at /run/kmod/kmod.sock serves the whole fleet: drone drn-(n+1) is device n.
//
// Environment: SERVER_URL (default http://server:8080), SIM_DRONES, SIM_SEED, LOG_LEVEL, and the
// queue sizes AGENT_HIGH_CAP and AGENT_NORMAL_CAP.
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
	"dronewatch/internal/contracts"
	"dronewatch/internal/platform/clock"
	"dronewatch/internal/platform/config"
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
	n, err := config.Int("SIM_DRONES", 5)
	if err != nil {
		return err
	}
	if n < 1 || n > 9999 {
		return errors.New("SIM_DRONES must be between 1 and 9999")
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
	url := config.String("SERVER_URL", "http://server:8080") + "/v1/ingest"

	// One HTTP client, and so one connection pool, for the whole fleet.
	client := &http.Client{Transport: shipper.NewTransport(n)}
	rng := rand.New(rand.NewPCG(uint64(seed), 1))

	// Every drone's kernel device runs in nominal mode.
	kmod := kbridge.NewSocket(kmodSocket, make([]kbridge.Mode, n), log)

	var wg sync.WaitGroup
	wg.Go(func() { kmod.Run(ctx) })
	for i := 1; i <= n; i++ {
		home := contracts.Location{Lat: 52.30 + float64(i%10)*0.02, Lon: 4.80 + float64(i/10%10)*0.03} // a grid around Amsterdam
		a := agent.New(agent.Config{
			DroneID:        fmt.Sprintf("drn-%04d", i),
			BootID:         uuid.Must(uuid.NewV7()).String(), // a new run on every start
			FirmwareVer:    firmwareVer,
			ReportInterval: reportInterval,
			Queue:          queue.Config{HighCap: highCap, NormalCap: normalCap},
			Shipper:        shipper.Config{URL: url, Client: client},
		}, kmod.Source(i-1), constEnv{home: home}, clock.Real{}, log)

		// Start each drone at a random point in its first reporting interval, so a fleet that
		// starts together doesn't send in lockstep.
		delay := time.Duration(rng.Int64N(int64(reportInterval)))
		wg.Go(func() {
			select {
			case <-ctx.Done():
			case <-time.After(delay):
				a.Run(ctx)
			}
		})
	}
	log.Info("dronesim running", "drones", n, "server", url)
	wg.Wait()
	return nil
}
