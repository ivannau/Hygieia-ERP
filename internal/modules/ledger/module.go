// Package ledger owns the book of record: chart of accounts, journals, and fiscal periods. It depends on no other domain module, which keeps it the sink of the module graph.
package ledger

import (
	"context"
	"embed"
	"io/fs"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Module is the ledger bounded context. It owns the "ledger" PostgreSQL schema and
// nothing else.
type Module struct {
	routes []contracts.Route
}

// Deps carries the infrastructure the HTTP handlers need.
type Deps struct {
	Querier postgres.Querier
	Shell   *httpapi.Shell
	IDs     ids.Generator
}

// WithHandlers returns a module that serves the ledger endpoints.
func (m *Module) WithHandlers(deps Deps) *Module {
	service := NewService(NewRepository(), deps.Querier, deps.IDs)
	return &Module{routes: ledgerRoutes(service, deps.Shell)}
}

// New returns the module.
func New() *Module { return &Module{} }

// ID returns the stable module identifier.
func (m *Module) ID() string { return "ledger" }

// Schema returns the PostgreSQL schema this module owns.
func (m *Module) Schema() string { return "ledger" }

// Requires lists the modules that must start before this one.
func (m *Module) Requires() []string { return []string{"org"} }

// Migrations returns the embedded migration files.
func (m *Module) Migrations() fs.FS {
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		// panic-ok: the migration tree is embedded at build time; a missing sub-tree means a broken binary.
		panic("ledger: embedded migrations: " + err.Error())
	}
	return migrations
}

// Permissions declares the capabilities this module contributes.
func (m *Module) Permissions() []contracts.Permission {
	return []contracts.Permission{
		{Key: "ledger.account.read", Description: "Read ledger accounts"},
		{Key: "ledger.account.write", Description: "Create ledger accounts"},
		{Key: "ledger.period.read", Description: "Read fiscal periods"},
		{Key: "ledger.period.close", Description: "Close a fiscal period"},
		{Key: "ledger.journal.read", Description: "Read journals"},
		{Key: "ledger.journal.post", Description: "Post a journal"},
	}
}

// Routes returns the endpoints this module contributes.
func (m *Module) Routes() []contracts.Route { return m.routes }

// Subscriptions stays empty until the first consumer lands.
func (m *Module) Subscriptions() []contracts.Subscription { return nil }

// Start has no background work yet.
func (m *Module) Start(context.Context) error { return nil }

// Stop has no background work yet.
func (m *Module) Stop(context.Context) error { return nil }
