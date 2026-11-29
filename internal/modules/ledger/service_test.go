package ledger

import (
	"context"
	"math"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
)

// service returns a service whose repository is unreachable: every test that
// reaches it fails, so a validation test proves the command stopped first.
func service() *Service {
	return NewService(NewRepository(), nil, ids.New())
}

func TestCreateAccountReportsInvalidFields(t *testing.T) {
	input := AccountInput{Code: "  ", Name: "", Kind: "cash"}
	_, err := service().CreateAccount(context.Background(), nil, testScope(), input)
	if got := declaredCode(err); got != "ledger.validation_failed" {
		t.Fatalf("code = %q, want ledger.validation_failed", got)
	}
	assertFields(t, err, []errs.Field{
		{Pointer: "/code", Code: "ledger.account.code_required"},
		{Pointer: "/name", Code: "ledger.account.name_required"},
		{Pointer: "/kind", Code: "ledger.account.kind_invalid"},
	})
}

func TestOpenFiscalPeriodRejectsMalformedPeriod(t *testing.T) {
	_, err := service().OpenFiscalPeriod(context.Background(), nil, testScope(), "2026-13")
	if got := declaredCode(err); got != "ledger.validation_failed" {
		t.Fatalf("code = %q, want ledger.validation_failed", got)
	}
	assertFields(t, err, []errs.Field{{Pointer: "/period", Code: "ledger.period.format_invalid"}})
}

func TestPostJournalReportsInvalidPosting(t *testing.T) {
	input := JournalInput{
		Period:   "2026-11",
		Source:   "manual",
		SourceID: "manual-1",
		Lines: []JournalLineInput{
			{AccountID: "account-cash", DebitMinor: math.MaxInt64, Currency: "IDR"},
			{AccountID: "account-cash", DebitMinor: 1, Currency: "IDR"},
			{AccountID: "account-revenue", CreditMinor: math.MaxInt64, Currency: "IDR"},
		},
	}
	_, err := service().PostJournal(context.Background(), nil, testScope(), input)
	if got := declaredCode(err); got != "ledger.validation_failed" {
		t.Fatalf("code = %q, want ledger.validation_failed", got)
	}
	assertFields(t, err, []errs.Field{{Pointer: "/lines/1/debit_minor", Code: "ledger.journal.total_invalid"}})
}
