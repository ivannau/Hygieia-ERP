package postgres

import (
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// SQLSTATE codes the adapter translates into domain kinds.
const (
	codeLockNotAvailable    = "55P03"
	codeQueryCanceled       = "57014"
	codeUniqueViolation     = "23505"
	codeForeignKeyViolation = "23503"
	codeCheckViolation      = "23514"
	codeSerialization       = "40001"
	codeDeadlock            = "40P01"
)

// ErrLockTimeout marks a statement that waited too long for a row lock.
var ErrLockTimeout error = errs.New(errs.KindUnavailable, "service.unavailable", "The row is locked by another transaction; retry later.")

// ErrStatementTimeout marks a statement cancelled by a timeout or a client.
var ErrStatementTimeout error = errs.New(errs.KindUnavailable, "request.timeout", "The request took too long and was cancelled.")

// IsLockTimeout reports whether err came from a lock wait that timed out.
func IsLockTimeout(err error) bool { return errors.Is(err, ErrLockTimeout) }

// IsStatementTimeout reports whether err came from a cancelled statement.
func IsStatementTimeout(err error) bool { return errors.Is(err, ErrStatementTimeout) }

// IsUniqueViolation reports whether err came from a unique-constraint violation.
// Repositories use it to map a write collision to a declared error instead of
// letting the storage code reach the transport.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == codeUniqueViolation
}

// MapError translates a driver error into the process error vocabulary. Anything
// unrecognised is returned unchanged so the transport reports it as internal
// rather than guessing a kind.
func MapError(err error) error {
	if err == nil {
		return nil
	}
	if isNoRows(err) {
		return errs.Wrap(errs.KindNotFound, "storage.not_found", "row not found", err)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case codeUniqueViolation:
		return errs.Wrap(errs.KindConflict, "storage.unique_violation", "value already exists", err)
	case codeForeignKeyViolation:
		return errs.Wrap(errs.KindInvalid, "storage.foreign_key_violation", "referenced row does not exist", err)
	case codeCheckViolation:
		return errs.Wrap(errs.KindInvalid, "storage.check_violation", "value violates a database constraint", err)
	case codeSerialization, codeDeadlock:
		return errs.Wrap(errs.KindConflict, "storage.serialization_failure", "transaction must be retried", err)
	case codeLockNotAvailable:
		return errs.Wrap(errs.KindUnavailable, "service.unavailable", "The row is locked by another transaction; retry later.", errors.Join(ErrLockTimeout, err))
	case codeQueryCanceled:
		return errs.Wrap(errs.KindUnavailable, "request.timeout", "The request took too long and was cancelled.", errors.Join(ErrStatementTimeout, err))
	default:
		return err
	}
}

// Retryable reports whether err is a serialization failure or a deadlock.
func Retryable(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == codeSerialization || pgErr.Code == codeDeadlock
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
