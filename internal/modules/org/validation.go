package org

import (
	"strings"
	"time"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// ValidateCompany checks the fields the caller controls and reports every
// failing field at once. It is pure: no I/O, no clock, no database.
func ValidateCompany(company Company) error {
	var fields []errs.Field
	if strings.TrimSpace(company.Code) == "" {
		fields = append(fields, errs.Field{Pointer: "/code", Code: "org.company.code_required"})
	}
	if strings.TrimSpace(company.Name) == "" {
		fields = append(fields, errs.Field{Pointer: "/name", Code: "org.company.name_required"})
	}
	if len(fields) == 0 {
		return nil
	}
	return errs.WithFields(ErrValidation, fields...)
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
