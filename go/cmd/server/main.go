// Command server is the central ingest and streaming server.
//
//	server migrate   apply the database migrations, then exit
//	server seed      load demo data, then exit (Phase 9)
//	server serve     serve agent ingest, the REST API and the WebSocket
//
// Environment: DATABASE_URL (required), HTTP_ADDR (default ":8080"), LOG_LEVEL.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dronewatch/internal/platform/clock"
	"dronewatch/internal/platform/config"
	"dronewatch/internal/server/api"
	"dronewatch/internal/server/hub"
	"dronewatch/internal/server/ingest"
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
		log.Info("seed: nothing to load yet (Phase 9)")
		return nil
	case "serve":
		return serve(ctx, dbURL, log)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func serve(ctx context.Context, dbURL string, log *slog.Logger) error {
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		return err
	}
	defer db.Close()

	h := hub.New(log)
	hubCtx, stopHub := context.WithCancel(context.Background())
	defer stopHub()
	go h.Run(hubCtx)

	mux := http.NewServeMux()
	mux.Handle("POST /v1/ingest", &ingest.Handler{Store: db, Pub: h, Clock: clock.Real{}, Log: log})
	mux.HandleFunc("GET /ws", h.ServeWS)
	(&api.API{Store: db, Log: log}).Register(mux)

	srv := &http.Server{
		Addr:              config.String("HTTP_ADDR", ":8080"),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: the Phase 7 command long-poll holds a response for 25 s.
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

	// Stop the hub first, which closes the WebSockets (Shutdown doesn't wait for them), then let
	// in-flight requests finish.
	stopHub()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
