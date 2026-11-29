package policy

import (
	"context"

	"github.com/ivannau/hygieia-erp/internal/platform/auth"
)

// RoleGate is a Decider that requires a configured role for the permissions it
// restricts and delegates every other permission to a fallback decider.
type RoleGate struct {
	fallback     Decider
	restrictions map[string][]string
}

// NewRoleGate builds a gate from the permission-to-role rules. A restricted
// permission is granted only to a principal holding one of its configured roles;
// an unrestricted permission is delegated to fallback, and a nil fallback
// behaves as AllowAll. The gate copies restrictions, so later changes to the
// caller's map or slices do not alter it.
func NewRoleGate(fallback Decider, restrictions map[string][]string) *RoleGate {
	if fallback == nil {
		fallback = AllowAll{}
	}
	rules := make(map[string][]string, len(restrictions))
	for permission, roles := range restrictions {
		rules[permission] = append([]string(nil), roles...)
	}
	return &RoleGate{fallback: fallback, restrictions: rules}
}

// Allowed reports whether the principal may use permission. A restricted
// permission requires at least one configured role; an empty list or an unnamed
// role denies. An unrestricted permission delegates to the fallback decider.
func (g *RoleGate) Allowed(ctx context.Context, principal auth.Principal, permission string) (bool, error) {
	roles, restricted := g.restrictions[permission]
	if !restricted {
		return g.fallback.Allowed(ctx, principal, permission)
	}
	for _, role := range roles {
		if role != "" && principal.HasRole(role) {
			return true, nil
		}
	}
	return false, nil
}
