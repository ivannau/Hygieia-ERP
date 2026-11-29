package billing

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// TestMapWriteErrorHidesStorageCodes pins R-API-008 at the repository write
// boundary while preserving the platform retry contract: non-retryable driver
// outcomes are rewritten to declared billing errors, and retryable serialization
// failures and deadlocks pass through so postgres.TxManager.Run can retry them.
func TestMapWriteErrorHidesStorageCodes(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		want        error
		retryable   bool
		passThrough bool
	}{
		{name: "unique violation", err: &pgconn.PgError{Code: "23505"}, want: ErrWriteConflict},
		{name: "check violation", err: &pgconn.PgError{Code: "23514"}, want: ErrValidation},
		{name: "foreign key violation", err: &pgconn.PgError{Code: "23503"}, want: ErrValidation},
		{name: "serialization failure", err: &pgconn.PgError{Code: "40001"}, retryable: true, passThrough: true},
		{name: "deadlock", err: &pgconn.PgError{Code: "40P01"}, retryable: true, passThrough: true},
		{
			name: "retry exhausted",
			// postgres.TxManager.Run builds this shape after a retryable
			// failure outlives its retry budget: a declared platform code with
			// the last driver error wrapped for logs, never a storage.* code.
			err: errs.Wrap(errs.KindUnavailable, "service.unavailable",
				"The transaction could not be completed; retry later.",
				&pgconn.PgError{Code: "40001"}),
			retryable:   true,
			passThrough: true,
		},
		{
			name: "other storage code",
			err:  &errs.Error{Kind: errs.KindNotFound, Code: "storage.not_found", Message: "row not found"},
			want: ErrWriteConflict,
		},
		{name: "non-storage error", err: postgres.ErrLockTimeout, passThrough: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := mapWriteError(test.err)
			if test.retryable {
				if !postgres.Retryable(got) {
					t.Fatalf("mapWriteError(%v) = %v, want a retryable error", test.err, got)
				}
			} else if test.want != nil && !errors.Is(got, test.want) {
				t.Fatalf("mapWriteError(%v) = %v, want %v", test.err, got, test.want)
			}
			var classified *errs.Error
			if errors.As(got, &classified) && strings.HasPrefix(classified.Code, "storage.") {
				t.Fatalf("mapWriteError leaked the storage code %q", classified.Code)
			}
			if test.passThrough && got != test.err {
				t.Fatalf("pass-through error was replaced: %v -> %v", test.err, got)
			}
		})
	}
}

// TestMapLineWriteErrorMapsUniqueToChargeConflict pins the one unique constraint
// a line insert can hit: the same charge twice on one invoice.
func TestMapLineWriteErrorMapsUniqueToChargeConflict(t *testing.T) {
	if got := mapLineWriteError(&pgconn.PgError{Code: "23505"}); !errors.Is(got, ErrChargeConflict) {
		t.Fatalf("unique line error = %v, want ErrChargeConflict", got)
	}
	if got := mapLineWriteError(&pgconn.PgError{Code: "23514"}); !errors.Is(got, ErrValidation) {
		t.Fatalf("check line error = %v, want ErrValidation", got)
	}
	retryable := &pgconn.PgError{Code: "40001"}
	if got := mapLineWriteError(retryable); got != retryable {
		t.Fatalf("retryable line error = %v, want it passed through", got)
	}
}
