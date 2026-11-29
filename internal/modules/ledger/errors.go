package ledger

import "github.com/ivannau/hygieia-erp/internal/kernel/errs"

// Declared domain errors. The explicit error type keeps them immutable at
// package scope and lets the transport map them without parsing strings.
var (
	// ErrValidation reports one or more invalid request fields; errs.WithFields
	// adds the JSON pointers and per-field reasons.
	ErrValidation error = errs.New(errs.KindInvalid, "ledger.validation_failed", "One or more fields are invalid.")
	// ErrAccountNotFound reports an account that is absent in this tenant scope.
	ErrAccountNotFound error = errs.New(errs.KindNotFound, "ledger.account.not_found", "The ledger account does not exist.")
	// ErrAccountCodeConflict reports an account code already used by the
	// company. A unique-constraint violation never escapes as storage.*.
	ErrAccountCodeConflict error = errs.New(errs.KindConflict, "ledger.account.code_conflict", "An account with this code already exists for the company.")
	// ErrPeriodNotFound reports a fiscal period that is absent in this tenant
	// scope.
	ErrPeriodNotFound error = errs.New(errs.KindNotFound, "ledger.period.not_found", "The fiscal period does not exist.")
	// ErrPeriodExists reports an already recorded fiscal period.
	ErrPeriodExists error = errs.New(errs.KindConflict, "ledger.period.already_exists", "The fiscal period is already recorded for the company.")
	// ErrPeriodClosed reports a posting or close that the period status forbids.
	ErrPeriodClosed error = errs.New(errs.KindConflict, "ledger.period.closed", "The fiscal period is closed and accepts no further postings.")
	// ErrPeriodVersionConflict reports an If-Match version that is no longer
	// current.
	ErrPeriodVersionConflict error = errs.New(errs.KindPrecondition, "ledger.period.version_conflict", "The fiscal period changed since it was read; re-read it and retry with the current ETag.")
	// ErrJournalNotFound reports a journal that is absent in this tenant scope.
	ErrJournalNotFound error = errs.New(errs.KindNotFound, "ledger.journal.not_found", "The journal does not exist.")
	// ErrJournalSourceConflict reports a source reference already posted for the
	// company. A unique-constraint violation never escapes as storage.*.
	ErrJournalSourceConflict error = errs.New(errs.KindConflict, "ledger.journal.source_conflict", "A journal is already posted for this source and source id.")
	// ErrJournalWriteConflict reports a journal or line write that collided with
	// an existing row identifier.
	ErrJournalWriteConflict error = errs.New(errs.KindConflict, "ledger.journal.write_conflict", "The journal could not be stored because a value already exists.")
	// ErrJournalAccountNotFound reports a journal line naming an account that does
	// not exist in the posting company.
	ErrJournalAccountNotFound error = errs.New(errs.KindInvalid, "ledger.journal.account_not_found", "A journal line names an account that does not exist in this company.")
)
