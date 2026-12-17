// Command server is the central ingest and streaming server.
//
//	server migrate   apply the database migrations, then exit
//	server seed      load the demo data once, then exit (a seeded database is left alone)
//	server serve     serve agent ingest, the REST API and the WebSocket
//
// Environment: DATABASE_URL (required), HTTP_ADDR (default ":8080"), LOG_LEVEL; for seed,
// SIM_DRONES (the simulated fleet's size, default 1000) and ALERT_*; and for serve:
//
//	DB_MAX_CONNS         database pool size (default 20)
//	INGEST_MAX_INFLIGHT  ingest transactions allowed at once, below DB_MAX_CONNS (default 16)
//	INGEST_TIMEOUT       time one ingest transaction may take (default 10s)
//	OFFLINE_AFTER        silence after which a drone is OFFLINE, at least (default 15s)
//	DELIVER_TIMEOUT      time a new command has to reach its drone (default 30s)
//	EXEC_TIMEOUT         time a delivered command has to report a result (default 30s)
//	ALERT_*              alert thresholds (§3.6); see .env.example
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

	"dronewatch/internal/platform/clock"
	"dronewatch/internal/platform/config"
	"dronewatch/internal/server/alerts"
	"dronewatch/internal/server/api"
	"dronewatch/internal/server/commands"
	"dronewatch/internal/server/hub"
	"dronewatch/internal/server/ingest"
	"dronewatch/internal/server/liveness"
	"dronewatch/internal/server/store"
)

func main() {
	log := config.Logger()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], log); err != nil {
		log.Error("server failed", "err", err)
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, log *slog.Logger) error {
	dbURL := config.String("DATABASE_URL", "")
	if len(args) != 1 || dbURL == "" {
		return errors.New("usage: DATABASE_URL=... server migrate | seed | serve")
	}
	switch args[0] {
	case "migrate":
		return store.Migrate(ctx, dbURL, log)
	case "seed":
		return seed(ctx, dbURL, log)
	case "serve":
		return serve(ctx, dbURL, log)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// seed loads the demo data (PLAN.md Phase 9) for a fleet of SIM_DRONES simulated drones. It
// reads the alert rules serve uses, so the seeded alert history follows the same thresholds.
func seed(ctx context.Context, dbURL string, log *slog.Logger) error {
	simDrones, err := config.Int("SIM_DRONES", 1000)
	if err != nil {
		return err
	}
	rules, err := alerts.RulesFromEnv()
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, dbURL, 1)
	if err != nil {
		return err
	}
	defer db.Close()
	res, err := db.Seed(ctx, clock.Real{}.Now(), simDrones, rules)
	if err != nil {
		return err
	}
	if res.Skipped {
		log.Info("seed: the database is already seeded")
		return nil
	}
	log.Info("seed loaded", "drones", res.Drones, "frames", res.Frames, "alerts", res.Alerts, "commands", res.Commands)
	return nil
}

// settings are serve's tunables, read from the environment.
type settings struct {
	maxConns, maxInflight       int
	ingestTimeout, offlineAfter time.Duration
	deliverTimeout, execTimeout time.Duration
	rules                       []alerts.Rule
}

func loadSettings() (settings, error) {
	var (
		st  settings
		err error
	)
	if st.maxConns, err = config.Int("DB_MAX_CONNS", 20); err != nil {
		return st, err
	}
	if st.maxInflight, err = config.Int("INGEST_MAX_INFLIGHT", 16); err != nil {
		return st, err
	}
	if st.ingestTimeout, err = config.Duration("INGEST_TIMEOUT", 10*time.Second); err != nil {
		return st, err
	}
	if st.offlineAfter, err = config.Duration("OFFLINE_AFTER", 15*time.Second); err != nil {
		return st, err
	}
	if st.deliverTimeout, err = config.Duration("DELIVER_TIMEOUT", 30*time.Second); err != nil {
		return st, err
	}
	if st.execTimeout, err = config.Duration("EXEC_TIMEOUT", 30*time.Second); err != nil {
		return st, err
	}
	if st.rules, err = alerts.RulesFromEnv(); err != nil {
		return st, err
	}
	// The slots must leave connections for the REST API and the liveness monitor, or a saturated
	// ingest would starve them.
	if st.maxInflight < 1 || st.maxInflight >= st.maxConns {
		return st, fmt.Errorf("INGEST_MAX_INFLIGHT (%d) must be at least 1 and below DB_MAX_CONNS (%d)", st.maxInflight, st.maxConns)
	}
	return st, nil
}

const (
	livenessInterval = time.Second      // how often the monitor sweeps (§3.6)
	commandSweep     = time.Second      // how often expired commands are timed out (§3.6)
	loadReportEvery  = 10 * time.Second // how often reportLoad looks at the drop counters
)

func serve(ctx context.Context, dbURL string, log *slog.Logger) error {
	st, err := loadSettings()
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, dbURL, int32(st.maxConns))
	if err != nil {
		return err
	}
	defer db.Close()

	h := hub.New(log)
	hubCtx, stopHub := context.WithCancel(context.Background())
	defer stopHub()
	go h.Run(hubCtx)

	clk := clock.Real{}
	monitor := &liveness.Monitor{
		Store: db, Pub: h, Clock: clk, Log: log,
		StartedAt: clk.Now(), OfflineAfter: st.offlineAfter, Interval: livenessInterval,
	}
	sweeper := &commands.Sweeper{Store: db, Pub: h, Clock: clk, Log: log, Interval: commandSweep}
	ingestHandler := ingest.NewHandler(db, h, clk, log, st.rules, st.maxInflight, st.ingestTimeout)

	// The background workers stop when the server shuts down, and serve waits for them.
	bgCtx, stopBackground := context.WithCancel(context.Background())
	var bg sync.WaitGroup
	bg.Go(func() { monitor.Run(bgCtx) })
	bg.Go(func() { sweeper.Run(bgCtx) })
	bg.Go(func() { reportLoad(bgCtx, log, ingestHandler, h) })
	defer func() { stopBackground(); bg.Wait() }()

	mux := http.NewServeMux()
	mux.Handle("POST /v1/ingest", ingestHandler)
	mux.HandleFunc("GET /ws", h.ServeWS)
	(&api.API{
		Store: db, Pub: h, Clock: clk, Log: log,
		DeliverTimeout: st.deliverTimeout, ExecTimeout: st.execTimeout, Stopping: bgCtx.Done(),
	}).Register(mux)

	srv := &http.Server{
		Addr:              config.String("HTTP_ADDR", ":8080"),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: the command long-poll (§3.2) holds a response for up to 25 s.
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	// Stop the hub first, which closes the WebSockets (Shutdown doesn't wait for them). Stopping
	// the background workers also answers the open command long-polls. Then let in-flight
	// requests finish.
	stopHub()
	stopBackground()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// reportLoad logs how many ingest requests were shed with 503 and how many WebSocket events
// were dropped, every loadReportEvery when either count has grown. Both drops are by design
// (house rule 3), and this line is where an operator, or the load test, sees how often they
// happen.
func reportLoad(ctx context.Context, log *slog.Logger, ing *ingest.Handler, h *hub.Hub) {
	t := time.NewTicker(loadReportEvery)
	defer t.Stop()
	var shed, dropped uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s, d := ing.Shed(), h.Dropped()
		if s == shed && d == dropped {
			continue
		}
		log.Info("load shed", "ingest_503", s-shed, "ws_events_dropped", d-dropped, "window", loadReportEvery.String())
		shed, dropped = s, d
	}
}
