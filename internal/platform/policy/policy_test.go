package policy

import (
	"context"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/platform/auth"
)

type denyAll struct{}

func (denyAll) Allowed(context.Context, auth.Principal, string) (bool, error) {
	return false, nil
}

func principalWithRoles(roles ...string) auth.Principal {
	return auth.Principal{Roles: roles}
}

func TestRoleGateRestrictedPermissionNeedsConfiguredRole(t *testing.T) {
	gate := NewRoleGate(AllowAll{}, map[string][]string{
		"claims.diagnosis.read":  {"claims-reviewer"},
		"claims.diagnosis.write": {"claims-writer", "claims-reviewer"},
	})
	ctx := context.Background()

	allowed, err := gate.Allowed(ctx, principalWithRoles("claims-reviewer"), "claims.diagnosis.read")
	if err != nil || !allowed {
		t.Fatalf("reviewer read = %v, %v; want true, nil", allowed, err)
	}
	allowed, err = gate.Allowed(ctx, principalWithRoles("claims-reviewer"), "claims.diagnosis.write")
	if err != nil || !allowed {
		t.Fatalf("reviewer write = %v, %v; want true, nil", allowed, err)
	}
	allowed, err = gate.Allowed(ctx, principalWithRoles("claims-writer"), "claims.diagnosis.write")
	if err != nil || !allowed {
		t.Fatalf("writer write = %v, %v; want true, nil", allowed, err)
	}
	allowed, err = gate.Allowed(ctx, principalWithRoles("claims-writer"), "claims.diagnosis.read")
	if err != nil || allowed {
		t.Fatalf("writer read = %v, %v; want false, nil", allowed, err)
	}
	allowed, err = gate.Allowed(ctx, principalWithRoles("unrelated", "claims-reviewer"), "claims.diagnosis.read")
	if err != nil || !allowed {
		t.Fatalf("multi-role principal read = %v, %v; want true, nil", allowed, err)
	}
	allowed, err = gate.Allowed(ctx, principalWithRoles("unrelated"), "claims.diagnosis.read")
	if err != nil || allowed {
		t.Fatalf("unrelated read = %v, %v; want false, nil", allowed, err)
	}
	allowed, err = gate.Allowed(ctx, auth.Principal{}, "claims.diagnosis.write")
	if err != nil || allowed {
		t.Fatalf("anonymous write = %v, %v; want false, nil", allowed, err)
	}
}

func TestRoleGateEmptyRoleListDenies(t *testing.T) {
	for name, roles := range map[string][]string{
		"nil":        nil,
		"empty":      {},
		"unnamed":    {""},
		"also-empty": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			gate := NewRoleGate(AllowAll{}, map[string][]string{"claims.diagnosis.read": roles})
			allowed, err := gate.Allowed(context.Background(), principalWithRoles("claims-reviewer"), "claims.diagnosis.read")
			if err != nil || allowed {
				t.Fatalf("allowed = %v, %v; want false, nil", allowed, err)
			}
			allowed, err = gate.Allowed(context.Background(), principalWithRoles(""), "claims.diagnosis.read")
			if err != nil || allowed {
				t.Fatalf("empty principal role allowed = %v, %v; want false, nil", allowed, err)
			}
		})
	}
}

func TestRoleGateDelegatesUnrestrictedPermission(t *testing.T) {
	ctx := context.Background()
	principal := principalWithRoles("claims-reviewer")

	allowGate := NewRoleGate(AllowAll{}, map[string][]string{"claims.diagnosis.read": {"claims-reviewer"}})
	allowed, err := allowGate.Allowed(ctx, principal, "claims.claim.read")
	if err != nil || !allowed {
		t.Fatalf("AllowAll fallback = %v, %v; want true, nil", allowed, err)
	}

	denyGate := NewRoleGate(denyAll{}, map[string][]string{"claims.diagnosis.read": {"claims-reviewer"}})
	allowed, err = denyGate.Allowed(ctx, principal, "claims.claim.read")
	if err != nil || allowed {
		t.Fatalf("deny fallback = %v, %v; want false, nil", allowed, err)
	}
	allowed, err = denyGate.Allowed(ctx, principal, "claims.diagnosis.read")
	if err != nil || !allowed {
		t.Fatalf("restricted permission with role = %v, %v; want true, nil", allowed, err)
	}
}

func TestRoleGateNilFallbackDefaultsToAllowAll(t *testing.T) {
	ctx := context.Background()
	gate := NewRoleGate(nil, map[string][]string{"claims.diagnosis.read": {"claims-reviewer"}})

	allowed, err := gate.Allowed(ctx, principalWithRoles("claims-reviewer"), "claims.diagnosis.read")
	if err != nil || !allowed {
		t.Fatalf("restricted with role = %v, %v; want true, nil", allowed, err)
	}
	allowed, err = gate.Allowed(ctx, auth.Principal{}, "claims.diagnosis.read")
	if err != nil || allowed {
		t.Fatalf("restricted without role = %v, %v; want false, nil", allowed, err)
	}
	allowed, err = gate.Allowed(ctx, auth.Principal{}, "claims.claim.read")
	if err != nil || !allowed {
		t.Fatalf("unrestricted with nil fallback = %v, %v; want true, nil", allowed, err)
	}
}

func TestRoleGateCopiesRestrictions(t *testing.T) {
	roles := []string{"claims-reviewer"}
	rules := map[string][]string{"claims.diagnosis.read": roles}
	gate := NewRoleGate(denyAll{}, rules)

	roles[0] = "mutated"
	rules["claims.diagnosis.read"] = []string{"replaced"}
	rules["claims.diagnosis.write"] = []string{"claims-reviewer"}

	allowed, err := gate.Allowed(context.Background(), principalWithRoles("claims-reviewer"), "claims.diagnosis.read")
	if err != nil || !allowed {
		t.Fatalf("original role after caller mutation = %v, %v; want true, nil", allowed, err)
	}
	allowed, err = gate.Allowed(context.Background(), principalWithRoles("mutated"), "claims.diagnosis.read")
	if err != nil || allowed {
		t.Fatalf("mutated role = %v, %v; want false, nil", allowed, err)
	}
	allowed, err = gate.Allowed(context.Background(), principalWithRoles("claims-reviewer"), "claims.diagnosis.write")
	if err != nil || allowed {
		t.Fatalf("added rule = %v, %v; want false, nil", allowed, err)
	}
}
