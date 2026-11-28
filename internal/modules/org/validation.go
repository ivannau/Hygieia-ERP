package org

import (
	"strings"
	"time"
)

// ValidateCompany checks the fields the caller controls. It is pure: no I/O, no
// clock, no database.
func ValidateCompany(company Company) error {
	if strings.TrimSpace(company.Code) == "" {
		return ErrCompanyCodeRequired
	}
	if strings.TrimSpace(company.Name) == "" {
		return ErrCompanyNameRequired
	}
	return nil
}

// ValidateFacility checks the fields the caller controls, including that the
// timezone is a real IANA zone rather than a fixed offset.
func ValidateFacility(facility Facility) error {
	if strings.TrimSpace(facility.CompanyID) == "" {
		return ErrFacilityCompany
	}
	if strings.TrimSpace(facility.Code) == "" {
		return ErrFacilityCodeRequired
	}
	if strings.TrimSpace(facility.Name) == "" {
		return ErrFacilityNameRequired
	}
	if _, err := time.LoadLocation(facility.Timezone); err != nil {
		return ErrFacilityTimezone
	}
	return nil
}
