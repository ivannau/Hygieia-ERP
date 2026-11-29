// Package auth carries the authenticated principal through context. It does not
// verify tokens: the OIDC verifier that produces a principal plugs in here once
// it is wired.
package auth

import "context"

// Principal is the authenticated caller. Issuer identifies the namespace the
// subject belongs to, so development identities cannot share an idempotency key
// namespace with a real deployment.
type Principal struct {
	Issuer  string
	Subject string
	Roles   []string
}

type contextKey struct{}

// With returns a child context carrying the principal.
func With(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, contextKey{}, principal)
}

// From returns the principal carried by ctx.
func From(ctx context.Context) (Principal, bool) {
	principal, ok := ctx.Value(contextKey{}).(Principal)
	return principal, ok
}

// HasRole reports whether the principal carries the role.
func (p Principal) HasRole(role string) bool {
	for _, candidate := range p.Roles {
		if candidate == role {
			return true
		}
	}
	return false
}
