// Package claims owns the claim register: a claim header, its coded billable
// lines, and its coded diagnoses, from draft through submission and the payer's
// adjudication. It stores billing references and diagnosis codes, never clinical
// records.
package claims

import (
	"context"
	"embed"
	"io/fs"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Module is the claims bounded context. It owns the "claims" PostgreSQL schema
// and nothing else.
type Module struct {
	routes []contracts.Route
}

// Deps carries the infrastructure the HTTP handlers need.
type Deps struct {
	Querier postgres.Querier
	Shell   *httpapi.Shell
	IDs     ids.Generator
	Clock   clock.Clock
}

// WithHandlers returns a module that serves the claim endpoints.
func (m *Module) WithHandlers(deps Deps) *Module {
	service := NewService(NewRepository(), deps.Querier, deps.IDs, deps.Clock)
	return &Module{routes: claimRoutes(service, deps.Shell)}
}

// New returns the module.
func New() *Module { return &Module{} }

// ID returns the stable module identifier.
func (m *Module) ID() string { return "claims" }

// Schema returns the PostgreSQL schema this module owns.
func (m *Module) Schema() string { return "claims" }

// Requires lists the modules that must start before this one.
func (m *Module) Requires() []string { return []string{"org", "party"} }

// Migrations returns the embedded migration files.
func (m *Module) Migrations() fs.FS {
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		// panic-ok: the migration tree is embedded at build time; a missing sub-tree means a broken binary.
		panic("claims: embedded migrations: " + err.Error())
	}
	return migrations
}

// Permissions declares the capabilities this module contributes.
func (m *Module) Permissions() []contracts.Permission {
	return []contracts.Permission{
		{Key: "claims.claim.read", Description: "Read claims"},
		{Key: "claims.claim.write", Description: "Create and maintain claims"},
		{Key: "claims.diagnosis.read", Description: "Read claim diagnosis codes"},
		{Key: "claims.diagnosis.write", Description: "Maintain claim diagnosis codes"},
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
