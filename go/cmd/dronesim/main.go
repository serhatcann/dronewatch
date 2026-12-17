// Command dronesim runs a fleet of simulated drones against the server.
//
// Phase 1 is the walking skeleton: SIM_DRONES drones (default 5) each POST constant telemetry and
// synthetic kernel logs to /v1/ingest every 2 s. Phase 3 adds the real agent (queue, retries) and
// Phase 4 the flight model and scenarios.
//
// Environment: SERVER_URL (default http://server:8080), SIM_DRONES, SIM_SEED, LOG_LEVEL.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"dronewatch/internal/agent/kbridge"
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
	url := config.String("SERVER_URL", "http://server:8080") + "/v1/ingest"

	// One HTTP client for the fleet, with an idle connection per drone so each keeps its
	// keep-alive connection.
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{MaxIdleConns: n, MaxIdleConnsPerHost: n},
	}

	var wg sync.WaitGroup
	for i := 1; i <= n; i++ {
		d := &drone{
			id:     fmt.Sprintf("drn-%04d", i),
			bootID: uuid.Must(uuid.NewV7()).String(), // a new run on every start
			// Home bases on a grid around Amsterdam.
			home:   contracts.Location{Lat: 52.30 + float64(i%10)*0.02, Lon: 4.80 + float64(i/10%10)*0.03},
			src:    kbridge.NewSyntheticSource(uint64(seed)*10_000+uint64(i), kernelRate),
			clock:  clock.Real{},
			client: client,
			url:    url,
			log:    log,
		}
		wg.Go(func() { d.run(ctx) })
	}
	log.Info("dronesim running", "drones", n, "server", url)
	wg.Wait()
	return nil
}
