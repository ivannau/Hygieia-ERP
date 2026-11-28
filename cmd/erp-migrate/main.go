// Command erp-migrate plans and applies module-owned migrations. Planning is
// offline; applying needs a migrate.Store backed by PostgreSQL.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/ivannau/hygieia-erp/internal/app"
	"github.com/ivannau/hygieia-erp/internal/kernel/registry"
	"github.com/ivannau/hygieia-erp/internal/platform/migrate"
)

func main() {
	list := flag.Bool("list", true, "list planned migrations")
	apply := flag.Bool("apply", false, "apply pending migrations (requires a PostgreSQL migrate.Store)")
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
	plan, err := migrate.Plan(modules.Order())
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

	if apply {
		return errors.New("-apply requires a migrate.Store backed by PostgreSQL; no database was touched")
	}
	if !list {
		return errors.New("nothing to do: pass -list or -apply")
	}
	return nil
}
