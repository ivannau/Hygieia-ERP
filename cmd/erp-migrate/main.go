// Command erp-migrate plans and applies module-owned migrations. Planning is
// offline; applying needs DATABASE_URL.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/ivannau/hygieia-erp/internal/app"
	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/kernel/registry"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/migrate"
	"github.com/ivannau/hygieia-erp/internal/platform/migrate/pgstore"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

func main() {
	list := flag.Bool("list", true, "list planned migrations")
	apply := flag.Bool("apply", false, "apply pending migrations (requires DATABASE_URL)")
	flag.Parse()

	if err := run(*list, *apply); err != nil {
		fmt.Fprintln(os.Stderr, "erp-migrate:", err)
		os.Exit(1)
	}
}

func run(list, apply bool) error {
	modules, err := registry.New(app.Modules(app.Deps{}))
	if err != nil {
		return fmt.Errorf("module graph: %w", err)
	}
	sources := append(migrate.SourcesFromModules(modules.Order()), idempotency.NewSource())
	plan, err := migrate.Plan(sources)
	if err != nil {
		return err
	}

	if list {
		if len(plan) == 0 {
			fmt.Println("no migrations found")
		} else {
			fmt.Printf("%-14s %s\n", "MODULE", "MIGRATION")
			for _, version := range plan {
				fmt.Printf("%-14s %s\n", version.Module, version.Name)
			}
		}
	}

	if !apply {
		if !list {
			return errors.New("nothing to do: pass -list or -apply")
		}
		return nil
	}

	dsn, err := config.Load(os.Environ()).Required("DATABASE_URL")
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := postgres.Open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()

	runner, err := migrate.NewRunner(pgstore.New(pool.Querier(), postgres.NewTxManager(pool)))
	if err != nil {
		return err
	}
	applied, err := runner.Run(ctx, sources)
	if err != nil {
		return err
	}
	fmt.Printf("applied %d migration(s)\n", len(applied))
	return nil
}
