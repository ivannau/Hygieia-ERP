package main

import (
	"context"
	"reflect"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/modules/claims"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
	"github.com/ivannau/hygieia-erp/internal/platform/policy"
)

func TestDiagnosisRestrictions(t *testing.T) {
	permissionKeys := []string{"claims.diagnosis.read", "claims.diagnosis.write"}
	cases := []struct {
		name    string
		environ []string
		want    []string
	}{
		{name: "unset defaults to claims-reviewer", environ: nil, want: []string{"claims-reviewer"}},
		{name: "set empty stays empty", environ: []string{"CLAIMS_DIAGNOSIS_ROLES="}, want: nil},
		{name: "whitespace only stays empty", environ: []string{"CLAIMS_DIAGNOSIS_ROLES=   "}, want: nil},
		{name: "commas only stay empty", environ: []string{"CLAIMS_DIAGNOSIS_ROLES=, ,"}, want: nil},
		{name: "a,,b drops the empty entry", environ: []string{"CLAIMS_DIAGNOSIS_ROLES=a,,b"}, want: []string{"a", "b"}},
		{name: "trim and drop empty entries", environ: []string{"CLAIMS_DIAGNOSIS_ROLES= claims-reviewer, ,claims-writer "}, want: []string{"claims-reviewer", "claims-writer"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := diagnosisRestrictions(config.Load(tc.environ))
			if len(got) != len(permissionKeys) {
				t.Fatalf("restriction count = %d, want %d", len(got), len(permissionKeys))
			}
			for _, permission := range permissionKeys {
				roles, ok := got[permission]
				if !ok {
					t.Fatalf("%s is missing from the restriction map", permission)
				}
				if !reflect.DeepEqual(roles, tc.want) {
					t.Fatalf("%s roles = %v, want %v", permission, roles, tc.want)
				}
			}
		})
	}
}

func TestDiagnosisRestrictionsRoleGate(t *testing.T) {
	permissionKeys := []string{"claims.diagnosis.read", "claims.diagnosis.write"}
	gate := policy.NewRoleGate(policy.AllowAll{}, diagnosisRestrictions(config.Load(nil)))
	ctx := context.Background()
	for _, permission := range permissionKeys {
		allowed, err := gate.Allowed(ctx, auth.Principal{}, permission)
		if err != nil || allowed {
			t.Fatalf("role-less %s = %v, %v; want false, nil", permission, allowed, err)
		}
		allowed, err = gate.Allowed(ctx, auth.Principal{Roles: []string{"claims-reviewer"}}, permission)
		if err != nil || !allowed {
			t.Fatalf("claims-reviewer %s = %v, %v; want true, nil", permission, allowed, err)
		}
	}
}

func TestDiagnosisRestrictionsUseDeclaredClaimsPermissions(t *testing.T) {
	declared := make(map[string]bool)
	for _, permission := range claims.New().Permissions() {
		declared[permission.Key] = true
	}
	for _, environ := range [][]string{nil, {"CLAIMS_DIAGNOSIS_ROLES="}} {
		restrictions := diagnosisRestrictions(config.Load(environ))
		for permission := range restrictions {
			if !declared[permission] {
				t.Fatalf("%s is not declared by the claims module; declared permissions: %v", permission, declared)
			}
		}
	}
}
