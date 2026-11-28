package party

import "github.com/ivannau/hygieia-erp/internal/kernel/errs"

// Declared domain errors, mapped by the transport without string matching.
var (
	ErrValidation          error = errs.New(errs.KindInvalid, "http.validation_failed", "One or more fields are invalid.")
	ErrKindInvalid         error = errs.New(errs.KindInvalid, "party.kind_invalid", "The party kind must be person or organization.")
	ErrDisplayNameRequired error = errs.New(errs.KindInvalid, "party.display_name_required", "The display name is required.")
	ErrScopeRequired       error = errs.New(errs.KindInvalid, "party.scope_required", "A party needs a company and facility.")
	ErrNotFound            error = errs.New(errs.KindNotFound, "party.not_found", "The party does not exist.")
	ErrVersionConflict     error = errs.New(errs.KindPrecondition, "party.version_conflict", "The party changed since it was read; re-read it and retry with the current ETag.")
)
