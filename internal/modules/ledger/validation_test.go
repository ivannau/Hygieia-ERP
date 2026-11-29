package ledger

import (
	"errors"
	"math"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// declaredCode returns the code of a classified error, or the empty string.
func declaredCode(err error) string {
	var classified *errs.Error
	if !errors.As(err, &classified) {
		return ""
	}
	return classified.Code
}

// fieldFailures returns the field failures a classified error carries.
func fieldFailures(err error) []errs.Field {
	var classified *errs.Error
	if !errors.As(err, &classified) {
		return nil
	}
	return classified.Fields
}

// assertFields compares the reported field failures with the expected list.
func assertFields(t *testing.T, err error, want []errs.Field) {
	t.Helper()
	got := fieldFailures(err)
	if len(got) != len(want) {
		t.Fatalf("fields = %+v, want %+v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("field %d = %+v, want %+v", index, got[index], want[index])
		}
	}
}

func TestValidateAccount(t *testing.T) {
	valid := Account{Code: "1000", Name: "Cash", Kind: AccountAsset}
	if err := ValidateAccount(valid); err != nil {
		t.Fatalf("valid account = %v, want nil", err)
	}
	tests := []struct {
		name   string
		mutate func(*Account)
		want   []errs.Field
	}{
		{
			name:   "empty code and name",
			mutate: func(account *Account) { account.Code = "  "; account.Name = "" },
			want: []errs.Field{
				{Pointer: "/code", Code: "ledger.account.code_required"},
				{Pointer: "/name", Code: "ledger.account.name_required"},
			},
		},
		{
			name:   "unknown kind",
			mutate: func(account *Account) { account.Kind = "cash" },
			want:   []errs.Field{{Pointer: "/kind", Code: "ledger.account.kind_invalid"}},
		},
		{
			name:   "missing kind",
			mutate: func(account *Account) { account.Kind = "" },
			want:   []errs.Field{{Pointer: "/kind", Code: "ledger.account.kind_invalid"}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			account := valid
			test.mutate(&account)
			err := ValidateAccount(account)
			if got := declaredCode(err); got != "ledger.validation_failed" {
				t.Fatalf("code = %q, want ledger.validation_failed", got)
			}
			assertFields(t, err, test.want)
		})
	}
}

func TestValidateFiscalPeriod(t *testing.T) {
	for _, period := range []string{"2026-01", "2026-12", "1999-06", "0001-01"} {
		if err := ValidateFiscalPeriod(period); err != nil {
			t.Fatalf("ValidateFiscalPeriod(%q) = %v, want nil", period, err)
		}
	}
	for _, period := range []string{"", "2026-1", "2026-13", "2026-00", "2026-1a", "2026/01", "26-01", "2026-01-01", " 2026-01"} {
		err := ValidateFiscalPeriod(period)
		if got := declaredCode(err); got != "ledger.validation_failed" {
			t.Fatalf("ValidateFiscalPeriod(%q) code = %q, want ledger.validation_failed", period, got)
		}
		assertFields(t, err, []errs.Field{{Pointer: "/period", Code: "ledger.period.format_invalid"}})
	}
}

// journalFixture returns a balanced two-line journal before mutation.
func journalFixture() Journal {
	return Journal{
		Period:   "2026-11",
		Source:   "manual",
		SourceID: "manual-1",
		Lines: []JournalLine{
			{AccountID: "account-cash", DebitMinor: 1000, Currency: "IDR"},
			{AccountID: "account-revenue", CreditMinor: 1000, Currency: "IDR"},
		},
	}
}

func TestValidateJournal(t *testing.T) {
	valid := journalFixture()
	if err := ValidateJournal(valid); err != nil {
		t.Fatalf("valid journal = %v, want nil", err)
	}
	tests := []struct {
		name   string
		mutate func(*Journal)
		want   []errs.Field
	}{
		{
			name:   "missing source references",
			mutate: func(journal *Journal) { journal.Source = " "; journal.SourceID = "" },
			want: []errs.Field{
				{Pointer: "/source", Code: "ledger.journal.source_required"},
				{Pointer: "/source_id", Code: "ledger.journal.source_id_required"},
			},
		},
		{
			name:   "single line",
			mutate: func(journal *Journal) { journal.Lines = journal.Lines[:1] },
			want: []errs.Field{
				{Pointer: "/lines", Code: "ledger.journal.lines_required"},
				{Pointer: "/lines", Code: "ledger.journal.unbalanced"},
			},
		},
		{
			name:   "unbalanced totals",
			mutate: func(journal *Journal) { journal.Lines[1].CreditMinor = 900 },
			want:   []errs.Field{{Pointer: "/lines", Code: "ledger.journal.unbalanced"}},
		},
		{
			name: "debit and credit on one line",
			mutate: func(journal *Journal) {
				journal.Lines[0].CreditMinor = 500
				journal.Lines[1].CreditMinor = 500
			},
			want: []errs.Field{{Pointer: "/lines/0", Code: "ledger.journal.line_unbalanced"}},
		},
		{
			name: "both amounts zero",
			mutate: func(journal *Journal) {
				journal.Lines[0].DebitMinor = 0
			},
			want: []errs.Field{
				{Pointer: "/lines/0", Code: "ledger.journal.line_unbalanced"},
				{Pointer: "/lines", Code: "ledger.journal.unbalanced"},
			},
		},
		{
			name:   "negative debit",
			mutate: func(journal *Journal) { journal.Lines[0].DebitMinor = -100 },
			want: []errs.Field{
				{Pointer: "/lines/0/debit_minor", Code: "ledger.journal.debit_invalid"},
				{Pointer: "/lines", Code: "ledger.journal.unbalanced"},
			},
		},
		{
			name:   "mixed currencies",
			mutate: func(journal *Journal) { journal.Lines[1].Currency = "USD" },
			want:   []errs.Field{{Pointer: "/lines/1/currency", Code: "ledger.journal.currency_mismatch"}},
		},
		{
			name:   "missing currency",
			mutate: func(journal *Journal) { journal.Lines[0].Currency = "" },
			want:   []errs.Field{{Pointer: "/lines/0/currency", Code: "ledger.journal.currency_required"}},
		},
		{
			name:   "missing account",
			mutate: func(journal *Journal) { journal.Lines[0].AccountID = "" },
			want:   []errs.Field{{Pointer: "/lines/0/account_id", Code: "ledger.journal.account_required"}},
		},
		{
			name: "debit total overflows int64",
			mutate: func(journal *Journal) {
				journal.Lines = []JournalLine{
					{AccountID: "account-cash", DebitMinor: math.MaxInt64, Currency: "IDR"},
					{AccountID: "account-cash", DebitMinor: 1, Currency: "IDR"},
					{AccountID: "account-revenue", CreditMinor: math.MaxInt64, Currency: "IDR"},
				}
			},
			want: []errs.Field{{Pointer: "/lines/1/debit_minor", Code: "ledger.journal.total_invalid"}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			journal := journalFixture()
			test.mutate(&journal)
			err := ValidateJournal(journal)
			if got := declaredCode(err); got != "ledger.validation_failed" {
				t.Fatalf("code = %q, want ledger.validation_failed", got)
			}
			assertFields(t, err, test.want)
		})
	}
}

func TestCanClosePeriod(t *testing.T) {
	if !CanClosePeriod(PeriodOpen) {
		t.Fatal("an open period must be closable")
	}
	for _, status := range []FiscalPeriodStatus{PeriodClosed, "", "pending"} {
		if CanClosePeriod(status) {
			t.Fatalf("status %q must not be closable", status)
		}
	}
}
