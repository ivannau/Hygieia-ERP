package claims

import "github.com/ivannau/hygieia-erp/internal/kernel/errs"

// Declared domain errors. The explicit error type keeps them immutable at
// package scope and lets the transport map them without parsing strings.
var (
	// ErrValidation reports one or more invalid request fields; errs.WithFields
	// adds the JSON pointers and per-field reasons.
	ErrValidation error = errs.New(errs.KindInvalid, "claims.claim.validation_failed", "One or more fields are invalid.")
	// ErrNotFound reports a claim that is absent in this tenant scope.
	ErrNotFound error = errs.New(errs.KindNotFound, "claims.claim.not_found", "The claim does not exist.")
	// ErrVersionConflict reports an If-Match version that is no longer current.
	ErrVersionConflict error = errs.New(errs.KindPrecondition, "claims.claim.version_conflict", "The claim changed since it was read; re-read it and retry with the current ETag.")
	// ErrStatusConflict reports a mutation the claim status forbids.
	ErrStatusConflict error = errs.New(errs.KindConflict, "claims.claim.status_conflict", "The claim status does not allow this change.")
	// ErrWriteConflict reports a write that collided with an existing claim or
	// line identifier. A unique-constraint violation never escapes as storage.*.
	ErrWriteConflict error = errs.New(errs.KindConflict, "claims.claim.write_conflict", "The claim could not be stored because a value already exists.")
	// ErrUnavailable reports a claim write the database could not accept; the
	// caller may retry later.
	ErrUnavailable error = errs.New(errs.KindUnavailable, "claims.claim.unavailable", "The claim could not be stored because the database is unavailable; retry later.")
	// ErrCurrencyMismatch reports a line currency that differs from the claim.
	ErrCurrencyMismatch error = errs.New(errs.KindInvalid, "claims.claim.currency_mismatch", "A line currency must equal the claim currency.")
	// ErrLineRequired reports a claim without a line or a zero claimed total.
	ErrLineRequired error = errs.New(errs.KindInvalid, "claims.claim.line_required", "A claim needs at least one line with a positive amount.")
	// ErrDiagnosisRequired reports a submission without a primary diagnosis.
	ErrDiagnosisRequired error = errs.New(errs.KindInvalid, "claims.claim.diagnosis_required", "A submitted claim needs at least one primary diagnosis.")
	// ErrApprovedExceedsClaim reports an approved amount above the claimed amount.
	ErrApprovedExceedsClaim error = errs.New(errs.KindInvalid, "claims.claim.approved_exceeds_claim", "The approved amount must not exceed the claimed amount.")
	// ErrPayerReferenceConflict reports a payer claim reference already recorded
	// for the same company and payer.
	ErrPayerReferenceConflict error = errs.New(errs.KindConflict, "claims.claim.payer_reference_conflict", "The payer claim reference is already recorded for this payer.")
	// ErrDiagnosisPrimaryRequired reports a diagnosis list without exactly one
	// primary diagnosis.
	ErrDiagnosisPrimaryRequired error = errs.New(errs.KindInvalid, "claims.diagnosis.primary_required", "The diagnosis list must name exactly one primary diagnosis.")
	// ErrDiagnosisDuplicate reports the same diagnosis system and code twice.
	ErrDiagnosisDuplicate error = errs.New(errs.KindInvalid, "claims.diagnosis.duplicate", "The same diagnosis system and code appear more than once.")
)
