// Package policy is the authorization decision point. Modules declare
// permissions; the decider answers whether a principal holds one.
package policy

import (
	"context"

	"github.com/ivannau/hygieia-erp/internal/platform/auth"
)

// Decider answers permission questions.
type Decider interface {
	Allowed(ctx context.Context, principal auth.Principal, permission string) (bool, error)
}

// AllowAll grants every permission. It exists for local development and tests;
// production wiring must supply a policy-backed decider.
type AllowAll struct{}

// Allowed always returns true.
func (AllowAll) Allowed(context.Context, auth.Principal, string) (bool, error) {
	return true, nil
}
