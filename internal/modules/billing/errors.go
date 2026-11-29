package billing

import "github.com/ivannau/hygieia-erp/internal/kernel/errs"

// Declared domain errors. The explicit error type keeps them immutable at
// package scope and lets the transport map them without parsing strings.
var (
	// ErrValidation reports one or more invalid request fields; errs.WithFields
	// adds the JSON pointers and per-field reasons.
	ErrValidation error = errs.New(errs.KindInvalid, "billing.invoice.validation_failed", "One or more fields are invalid.")
	// ErrNotFound reports an invoice that is absent in this tenant scope.
	ErrNotFound error = errs.New(errs.KindNotFound, "billing.invoice.not_found", "The invoice does not exist.")
	// ErrVersionConflict reports an If-Match version that is no longer current.
	ErrVersionConflict error = errs.New(errs.KindPrecondition, "billing.invoice.version_conflict", "The invoice changed since it was read; re-read it and retry with the current ETag.")
	// ErrStatusConflict reports a mutation the invoice status forbids.
	ErrStatusConflict error = errs.New(errs.KindConflict, "billing.invoice.status_conflict", "The invoice status does not allow this change.")
	// ErrWriteConflict reports a write that collided with an existing invoice
	// identifier. A unique-constraint violation never escapes as storage.*.
	ErrWriteConflict error = errs.New(errs.KindConflict, "billing.invoice.write_conflict", "The invoice could not be stored because a value already exists.")
	// ErrChargeConflict reports a charge already recorded on the invoice. The
	// schema's unique (invoice_id, charge_id) constraint is the source.
	ErrChargeConflict error = errs.New(errs.KindConflict, "billing.invoice.charge_conflict", "The charge is already recorded on this invoice.")
	// ErrLineRequired reports an invoice without a line or an issue with a zero
	// total.
	ErrLineRequired error = errs.New(errs.KindInvalid, "billing.invoice.line_required", "An invoice needs at least one line, and an issued invoice needs a positive total.")
)
