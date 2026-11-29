package claims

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
// outcomes are rewritten to declared claim errors, and retryable serialization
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

func TestErrUnavailableCarriesTheDeclaredCode(t *testing.T) {
	if got := errs.KindOf(ErrUnavailable); got != errs.KindUnavailable {
		t.Fatalf("kind = %s, want unavailable", got)
	}
	var classified *errs.Error
	if !errors.As(ErrUnavailable, &classified) || classified.Code != "claims.claim.unavailable" {
		t.Fatalf("code = %v, want claims.claim.unavailable", classified)
	}
}
