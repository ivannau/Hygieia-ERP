// Package app is the composition root. It is the only package that lists
// concrete modules; the kernel registry resolves their startup order from the
// declared dependencies.
package app

import (
	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/modules/billing"
	"github.com/ivannau/hygieia-erp/internal/modules/chargecapture"
	"github.com/ivannau/hygieia-erp/internal/modules/inventory"
	"github.com/ivannau/hygieia-erp/internal/modules/ledger"
	"github.com/ivannau/hygieia-erp/internal/modules/org"
	"github.com/ivannau/hygieia-erp/internal/modules/party"
	"github.com/ivannau/hygieia-erp/internal/modules/pricing"
)

// Modules returns every compiled-in module. The order here is irrelevant: the
// registry sorts by Requires and rejects cycles, missing dependencies, shared
// schemas, and duplicate permissions.
func Modules() []contracts.Module {
	return []contracts.Module{
		org.New(),
		party.New(),
		pricing.New(),
		chargecapture.New(),
		inventory.New(),
		ledger.New(),
		billing.New(),
	}
}
