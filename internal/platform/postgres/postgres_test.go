package postgres

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

func TestMapErrorKinds(t *testing.T) {
	cases := []struct {
		name string
		err  error
		kind errs.Kind
	}{
		{"unique", &pgconn.PgError{Code: "23505"}, errs.KindConflict},
		{"foreign key", &pgconn.PgError{Code: "23503"}, errs.KindInvalid},
		{"check", &pgconn.PgError{Code: "23514"}, errs.KindInvalid},
		{"serialization", &pgconn.PgError{Code: "40001"}, errs.KindConflict},
		{"deadlock", &pgconn.PgError{Code: "40P01"}, errs.KindConflict},
		{"no rows", pgx.ErrNoRows, errs.KindNotFound},
		{"lock timeout", &pgconn.PgError{Code: "55P03"}, errs.KindUnavailable},
		{"statement timeout", &pgconn.PgError{Code: "57014"}, errs.KindUnavailable},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := errs.KindOf(MapError(testCase.err)); got != testCase.kind {
				t.Fatalf("kind = %s, want %s", got, testCase.kind)
			}
		})
	}
}

func TestMapErrorPassesUnknownErrors(t *testing.T) {
	cause := errors.New("boom")
	mapped := MapError(cause)
	if mapped != cause {
		t.Fatalf("MapError changed an unknown error: %v", mapped)
	}
}

func TestTimeoutSentinels(t *testing.T) {
	locked := MapError(&pgconn.PgError{Code: "55P03"})
	if !IsLockTimeout(locked) {
		t.Fatalf("lock timeout not recognised: %v", locked)
	}
	cancelled := MapError(&pgconn.PgError{Code: "57014"})
	if !IsStatementTimeout(cancelled) {
		t.Fatalf("statement timeout not recognised: %v", cancelled)
	}
	var classified *errs.Error
	if !errors.As(cancelled, &classified) || classified.Code != "request.timeout" {
		t.Fatalf("statement timeout code = %v", classified)
	}
}

func TestRetryable(t *testing.T) {
	if !Retryable(&pgconn.PgError{Code: "40001"}) {
		t.Fatal("serialization failure must be retryable")
	}
	if Retryable(&pgconn.PgError{Code: "23505"}) {
		t.Fatal("unique violation must not be retryable")
	}
	if Retryable(errors.New("plain")) {
		t.Fatal("an unclassified error must not be retryable")
	}
}
