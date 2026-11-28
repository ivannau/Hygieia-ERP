// Command erp-worker runs background work: outbox relay, schedulers, and
// per-module consumers. It shares the module graph with erp-api but no HTTP
// listener.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ivannau/hygieia-erp/internal/app"
	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/kernel/registry"
	"github.com/ivannau/hygieia-erp/internal/platform/obs"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "erp-worker:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := config.Load(os.Environ())
	logger := obs.NewLogger(cfg.String("LOG_LEVEL", "info"))

	modules, err := registry.New(app.Modules(app.Deps{}))
	if err != nil {
		return fmt.Errorf("module graph: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := modules.Start(ctx); err != nil {
		return fmt.Errorf("start modules: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := modules.Stop(shutdownCtx); err != nil {
			logger.Error("stop modules", "error", err)
		}
	}()

	// The outbox relay needs a persistent store, so this binary is deliberately
	// idle rather than silently dropping the events it cannot deliver.
	logger.Warn("outbox relay is not wired; module subscriptions receive no events until the transactional outbox lands")

	<-ctx.Done()
	logger.Info("worker stopping")
	return nil
}
