// Command erp-api serves the Hygieia-ERP HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ivannau/hygieia-erp/internal/app"
	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/registry"
	"github.com/ivannau/hygieia-erp/internal/platform/audit"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/obs"
	"github.com/ivannau/hygieia-erp/internal/platform/policy"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "erp-api:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := config.Load(os.Environ())
	logger := obs.NewLogger(cfg.String("LOG_LEVEL", "info"))

	restrictions := diagnosisRestrictions(cfg)
	diagnosisRoles := restrictions["claims.diagnosis.read"]
	logger.Warn("claims.diagnosis.read and claims.diagnosis.write require a configured role; other permissions fall back to AllowAll",
		"claims_diagnosis_roles", diagnosisRoles)
	if len(diagnosisRoles) == 0 {
		logger.Warn("CLAIMS_DIAGNOSIS_ROLES is empty; all claim diagnosis access is denied")
	}

	devMode := cfg.String("APP_ENV", "development") == "development"
	if !devMode {
		logger.Warn("no OIDC verifier is configured; requests without a principal are rejected")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dsn, err := cfg.Required("DATABASE_URL")
	if err != nil {
		return err
	}
	pool, err := postgres.Open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()

	tx := postgres.NewTxManager(pool)
	fingerprintKey := cfg.String("IDEMPOTENCY_FINGERPRINT_KEY", "")
	if devMode && fingerprintKey == "" {
		fingerprintKey = idempotency.DevelopmentKey
	}
	fingerprints, err := idempotency.NewFingerprinter(fingerprintKey, devMode)
	if err != nil {
		return err
	}
	shell := httpapi.NewShell(tx, idempotency.NewRepository(), fingerprints, ids.New(), logger,
		&audit.LogRecorder{Logger: logger})

	modules, err := registry.New(app.Modules(app.Deps{
		Querier: pool.Querier(),
		Shell:   shell,
		IDs:     ids.New(),
		Clock:   clock.System{},
	}))
	if err != nil {
		return fmt.Errorf("module graph: %w", err)
	}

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

	server := httpapi.New(httpapi.Options{
		Addr:     cfg.String("HTTP_ADDR", ":8080"),
		Logger:   logger,
		Registry: modules,
		Policy:   policy.NewRoleGate(policy.AllowAll{}, restrictions),
		DevMode:  devMode,
		Ready:    pool.Ping,
	})

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", server.Addr())
		errCh <- server.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		stop()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		logger.Info("shutting down")
		return server.Shutdown(shutdownCtx)
	}
}
