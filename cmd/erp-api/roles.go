package main

import (
	"strings"

	"github.com/ivannau/hygieia-erp/internal/kernel/config"
)

// diagnosisRestrictions maps the claim diagnosis permissions to the roles named
// by CLAIMS_DIAGNOSIS_ROLES. An unset variable defaults to claims-reviewer; a
// variable set to empty, or to entries that trim away, yields an empty role list
// that denies both permissions.
func diagnosisRestrictions(cfg *config.Config) map[string][]string {
	roles := []string{"claims-reviewer"}
	if raw, configured := cfg.Lookup("CLAIMS_DIAGNOSIS_ROLES"); configured {
		roles = nil
		for _, role := range strings.Split(raw, ",") {
			if role = strings.TrimSpace(role); role != "" {
				roles = append(roles, role)
			}
		}
	}
	return map[string][]string{
		"claims.diagnosis.read":  roles,
		"claims.diagnosis.write": roles,
	}
}
