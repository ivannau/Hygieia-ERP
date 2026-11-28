package org

import "github.com/ivannau/hygieia-erp/internal/kernel/errs"

// Declared domain errors. The explicit error type keeps them immutable at
// package scope and lets the transport map them without parsing strings.
var (
	ErrValidation           error = errs.New(errs.KindInvalid, "http.validation_failed", "One or more fields are invalid.")
	ErrCompanyCodeRequired  error = errs.New(errs.KindInvalid, "org.company.code_required", "The company code is required.")
	ErrCompanyNameRequired  error = errs.New(errs.KindInvalid, "org.company.name_required", "The company name is required.")
	ErrFacilityCodeRequired error = errs.New(errs.KindInvalid, "org.facility.code_required", "facility code is required")
	ErrFacilityNameRequired error = errs.New(errs.KindInvalid, "org.facility.name_required", "facility name is required")
	ErrFacilityCompany      error = errs.New(errs.KindInvalid, "org.facility.company_required", "facility must name its company")
	ErrFacilityTimezone     error = errs.New(errs.KindInvalid, "org.facility.timezone_invalid", "facility timezone must be an IANA zone")
	ErrCompanyNotFound      error = errs.New(errs.KindNotFound, "org.company.not_found", "company does not exist")
	ErrVersionConflict      error = errs.New(errs.KindPrecondition, "org.version_conflict", "The company changed since it was read; re-read it and retry with the current ETag.")
)
