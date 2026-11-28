// Package pricing owns what is billable and at what price: billable items, price lists, and payer contracts with effective dates.
package pricing

import (
	"context"
	"embed"
	"io/fs"

	"github.com/ivannau/hygieia-erp/contracts"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Module is the pricing bounded context. It owns the "pricing" PostgreSQL schema and
// nothing else.
type Module struct{}

// New returns the module.
func New() *Module { return &Module{} }

// ID returns the stable module identifier.
func (m *Module) ID() string { return "pricing" }

// Schema returns the PostgreSQL schema this module owns.
func (m *Module) Schema() string { return "pricing" }

// Requires lists the modules that must start before this one.
func (m *Module) Requires() []string { return []string{"org"} }

// Migrations returns the embedded migration files.
func (m *Module) Migrations() fs.FS {
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		// panic-ok: the migration tree is embedded at build time; a missing sub-tree means a broken binary.
		panic("pricing: embedded migrations: " + err.Error())
	}
	return migrations
}

// Permissions declares the capabilities this module contributes.
func (m *Module) Permissions() []contracts.Permission {
	return []contracts.Permission{
		{Key: "pricing.item.read", Description: "Read billable items"},
		{Key: "pricing.price.write", Description: "Maintain prices and payer contracts"},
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
