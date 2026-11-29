// Package app is the composition root. It is the only package that lists
// concrete modules; the kernel registry resolves their startup order from the
// declared dependencies.
package app

import (
	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/modules/billing"
	"github.com/ivannau/hygieia-erp/internal/modules/chargecapture"
	"github.com/ivannau/hygieia-erp/internal/modules/claims"
	"github.com/ivannau/hygieia-erp/internal/modules/inventory"
	"github.com/ivannau/hygieia-erp/internal/modules/ledger"
	"github.com/ivannau/hygieia-erp/internal/modules/org"
	"github.com/ivannau/hygieia-erp/internal/modules/party"
	"github.com/ivannau/hygieia-erp/internal/modules/pricing"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// Deps carries the infrastructure modules need. A nil Querier builds the
// catalog without HTTP routes, which is what the migration planner needs; a nil
// Clock falls back to the system clock.
type Deps struct {
	Querier postgres.Querier
	Shell   *httpapi.Shell
	IDs     ids.Generator
	Clock   clock.Clock
}

// Modules returns every compiled-in module. The order here is irrelevant: the
// registry sorts by Requires and rejects cycles, missing dependencies, shared
// schemas, and duplicate permissions.
func Modules(deps Deps) []contracts.Module {
	if deps.Clock == nil {
		deps.Clock = clock.System{}
	}
	orgModule := org.New()
	partyModule := party.New()
	claimsModule := claims.New()
	ledgerModule := ledger.New()
	billingModule := billing.New()
	if deps.Querier != nil {
		orgModule = orgModule.WithHandlers(org.Deps{Querier: deps.Querier, Shell: deps.Shell, IDs: deps.IDs})
		partyModule = partyModule.WithHandlers(party.Deps{Querier: deps.Querier, Shell: deps.Shell, IDs: deps.IDs})
		claimsModule = claimsModule.WithHandlers(claims.Deps{Querier: deps.Querier, Shell: deps.Shell, IDs: deps.IDs, Clock: deps.Clock})
		ledgerModule = ledgerModule.WithHandlers(ledger.Deps{Querier: deps.Querier, Shell: deps.Shell, IDs: deps.IDs})
		billingModule = billingModule.WithHandlers(billing.Deps{Querier: deps.Querier, Shell: deps.Shell, IDs: deps.IDs, Clock: deps.Clock})
	}
	return []contracts.Module{
		orgModule,
		partyModule,
		pricing.New(),
		chargecapture.New(),
		inventory.New(),
		ledgerModule,
		billingModule,
		claimsModule,
	}
}
