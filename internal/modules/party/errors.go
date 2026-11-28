package party

import "github.com/ivannau/hygieia-erp/internal/kernel/errs"

// Declared domain errors, mapped by the transport without string matching.
var (
	ErrKindInvalid         error = errs.New(errs.KindInvalid, "party.kind_invalid", "party kind must be person or organization")
	ErrDisplayNameRequired error = errs.New(errs.KindInvalid, "party.display_name_required", "party display name is required")
	ErrScopeRequired       error = errs.New(errs.KindInvalid, "party.scope_required", "party needs a company and facility")
	ErrNotFound            error = errs.New(errs.KindNotFound, "party.not_found", "party does not exist")
	ErrVersionConflict     error = errs.New(errs.KindConflict, "party.version_conflict", "the row changed since it was read")
)
