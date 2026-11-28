// Package tenancy carries the company/facility scope through context. Every
// repository call reads it from here; there is no default and no global.
package tenancy

import (
	"context"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

type contextKey struct{}

// With returns a child context carrying the scope.
func With(ctx context.Context, scope contracts.TenantScope) context.Context {
	return context.WithValue(ctx, contextKey{}, scope)
}

// From returns the scope carried by ctx.
func From(ctx context.Context) (contracts.TenantScope, bool) {
	scope, ok := ctx.Value(contextKey{}).(contracts.TenantScope)
	return scope, ok && scope.Valid()
}

// Require returns the scope carried by ctx or a classified error. A command that
// cannot establish its tenant must fail closed.
func Require(ctx context.Context) (contracts.TenantScope, error) {
	scope, ok := From(ctx)
	if !ok {
		return contracts.TenantScope{}, errs.New(
			errs.KindForbidden,
			"tenant.scope_missing",
			"request has no company/facility scope",
		)
	}
	return scope, nil
}
