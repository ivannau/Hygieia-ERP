package postgres

import (
	"errors"
	"fmt"
	"strings"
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

func TestIsUniqueViolation(t *testing.T) {
	if !IsUniqueViolation(&pgconn.PgError{Code: "23505"}) {
		t.Fatal("unique violation was not recognised")
	}
	if !IsUniqueViolation(fmt.Errorf("insert claim: %w", &pgconn.PgError{Code: "23505"})) {
		t.Fatal("a wrapped unique violation was not recognised")
	}
	if IsUniqueViolation(&pgconn.PgError{Code: "23514"}) {
		t.Fatal("a check violation was reported as unique")
	}
	if IsUniqueViolation(errors.New("plain")) {
		t.Fatal("a plain error was reported as unique")
	}
	if IsUniqueViolation(nil) {
		t.Fatal("nil was reported as unique")
	}
}

// TestRetryExhaustedCarriesPublicCode pins R-API-008 at the retry boundary:
// the client-visible code is service.unavailable, never a storage code, while
// the last driver error stays wrapped for logs.
func TestRetryExhaustedCarriesPublicCode(t *testing.T) {
	cases := []struct {
		name  string
		cause error
	}{
		{"driver error", &pgconn.PgError{Code: "40001"}},
		{"classified storage error", MapError(&pgconn.PgError{Code: "40001"})},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := retryExhausted(testCase.cause)
			if got := errs.KindOf(err); got != errs.KindUnavailable {
				t.Fatalf("kind = %s, want unavailable", got)
			}
			var visible *errs.Error
			if !errors.As(err, &visible) {
				t.Fatalf("retry exhaustion is not classified: %v", err)
			}
			// The first classified error is the one httpapi.WriteProblem emits.
			if visible.Code != "service.unavailable" {
				t.Fatalf("public code = %q, want service.unavailable", visible.Code)
			}
			if strings.HasPrefix(visible.Code, "storage.") {
				t.Fatalf("retry exhaustion leaked the storage code %q", visible.Code)
			}
			message := strings.ToLower(visible.Message)
			for _, forbidden := range []string{"storage", "postgres", "driver"} {
				if strings.Contains(message, forbidden) {
					t.Fatalf("public message %q mentions %q", visible.Message, forbidden)
				}
			}
			if !errors.Is(err, testCase.cause) {
				t.Fatal("the driver cause is not wrapped for logs")
			}
		})
	}
}
