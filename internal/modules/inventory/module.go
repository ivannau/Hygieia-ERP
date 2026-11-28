// Package inventory owns physical stock truth: items, batches with expiry, and append-only movements that support first-expired-first-out allocation.
package inventory

import (
	"context"
	"embed"
	"io/fs"

	"github.com/ivannau/hygieia-erp/contracts"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Module is the inventory bounded context. It owns the "inventory" PostgreSQL schema and
// nothing else.
type Module struct{}

// New returns the module.
func New() *Module { return &Module{} }

// ID returns the stable module identifier.
func (m *Module) ID() string { return "inventory" }

// Schema returns the PostgreSQL schema this module owns.
func (m *Module) Schema() string { return "inventory" }

// Requires lists the modules that must start before this one.
func (m *Module) Requires() []string { return []string{"org"} }

// Migrations returns the embedded migration files.
func (m *Module) Migrations() fs.FS {
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		// panic-ok: the migration tree is embedded at build time; a missing sub-tree means a broken binary.
		panic("inventory: embedded migrations: " + err.Error())
	}
	return migrations
}

// Permissions declares the capabilities this module contributes.
func (m *Module) Permissions() []contracts.Permission {
	return []contracts.Permission{
		{Key: "inventory.stock.read", Description: "Read stock and expiries"},
		{Key: "inventory.stock.adjust", Description: "Record a stock movement"},
	}
}

// Routes stays empty until the first repository and handler land.
func (m *Module) Routes() []contracts.Route { return nil }

// Subscriptions stays empty until the first consumer lands.
func (m *Module) Subscriptions() []contracts.Subscription { return nil }

// Start has no background work yet.
func (m *Module) Start(context.Context) error { return nil }

// Stop has no background work yet.
func (m *Module) Stop(context.Context) error { return nil }
