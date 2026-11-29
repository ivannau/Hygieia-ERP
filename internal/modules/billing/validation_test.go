package billing

import (
	"errors"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// invoiceFixture is an invoice that passes every check, so each case changes one
// field to isolate the rule it exercises.
func invoiceFixture() Invoice {
	return Invoice{
		CompanyID:  "company-1",
		FacilityID: "facility-1",
		PayerCode:  "BPJS",
		Currency:   "IDR",
		TotalMinor: 1500000,
		Lines: []InvoiceLine{
			{ChargeID: "charge-1", AmountMinor: 1250000, Currency: "IDR"},
			{ChargeID: "charge-2", AmountMinor: 250000, Currency: "IDR"},
		},
	}
}

// declaredCode returns the problem code of a classified error.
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

func TestValidateInvoice(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Invoice)
		want   []errs.Field
	}{
		{
			name:   "valid invoice",
			mutate: func(*Invoice) {},
		},
		{
			name:   "optional encounter reference",
			mutate: func(invoice *Invoice) { invoice.EncounterRef = "encounter-1" },
		},
		{
			name:   "zero line amount",
			mutate: func(invoice *Invoice) { invoice.Lines[0].AmountMinor = 0 },
		},
		{
			name:   "missing payer",
			mutate: func(invoice *Invoice) { invoice.PayerCode = " " },
			want:   []errs.Field{{Pointer: "/payer_code", Code: "billing.invoice.payer_required"}},
		},
		{
			name:   "currency lower case",
			mutate: func(invoice *Invoice) { invoice.Currency = "idr" },
			want:   []errs.Field{{Pointer: "/currency", Code: "billing.invoice.currency_invalid"}},
		},
		{
			name:   "currency too short",
			mutate: func(invoice *Invoice) { invoice.Currency = "ID" },
			want:   []errs.Field{{Pointer: "/currency", Code: "billing.invoice.currency_invalid"}},
		},
		{
			name:   "currency too long",
			mutate: func(invoice *Invoice) { invoice.Currency = "IDRX" },
			want:   []errs.Field{{Pointer: "/currency", Code: "billing.invoice.currency_invalid"}},
		},
		{
			name:   "currency with a digit",
			mutate: func(invoice *Invoice) { invoice.Currency = "ID1" },
			want:   []errs.Field{{Pointer: "/currency", Code: "billing.invoice.currency_invalid"}},
		},
		{
			name:   "no lines",
			mutate: func(invoice *Invoice) { invoice.Lines = nil },
			want:   []errs.Field{{Pointer: "/lines", Code: "billing.invoice.line_required"}},
		},
		{
			name:   "line without a charge",
			mutate: func(invoice *Invoice) { invoice.Lines[0].ChargeID = "" },
			want:   []errs.Field{{Pointer: "/lines/0/charge_id", Code: "billing.invoice.charge_required"}},
		},
		{
			name:   "negative line amount",
			mutate: func(invoice *Invoice) { invoice.Lines[0].AmountMinor = -1 },
			want:   []errs.Field{{Pointer: "/lines/0/amount_minor", Code: "billing.invoice.amount_invalid"}},
		},
		{
			name:   "line currency differs from the invoice",
			mutate: func(invoice *Invoice) { invoice.Lines[1].Currency = "USD" },
			want:   []errs.Field{{Pointer: "/lines/1/currency", Code: "billing.invoice.currency_mismatch"}},
		},
		{
			name:   "duplicate charge on one invoice",
			mutate: func(invoice *Invoice) { invoice.Lines[1].ChargeID = "charge-1" },
			want:   []errs.Field{{Pointer: "/lines/1/charge_id", Code: "billing.invoice.charge_duplicate"}},
		},
		{
			name: "every invalid member",
			mutate: func(invoice *Invoice) {
				invoice.PayerCode = ""
				invoice.Currency = "idr"
				invoice.Lines[0].ChargeID = ""
				invoice.Lines[0].AmountMinor = -1
			},
			want: []errs.Field{
				{Pointer: "/payer_code", Code: "billing.invoice.payer_required"},
				{Pointer: "/currency", Code: "billing.invoice.currency_invalid"},
				{Pointer: "/lines/0/charge_id", Code: "billing.invoice.charge_required"},
				{Pointer: "/lines/0/amount_minor", Code: "billing.invoice.amount_invalid"},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			invoice := invoiceFixture()
			test.mutate(&invoice)
			err := ValidateInvoice(invoice)
			if len(test.want) == 0 {
				if err != nil {
					t.Fatalf("valid invoice rejected: %v", err)
				}
				return
			}
			if got := declaredCode(err); got != "billing.invoice.validation_failed" {
				t.Fatalf("code = %q, want billing.invoice.validation_failed", got)
			}
			got := fieldFailures(err)
			if len(got) != len(test.want) {
				t.Fatalf("fields = %v, want %v", got, test.want)
			}
			for index, want := range test.want {
				if got[index] != want {
					t.Fatalf("field %d = %v, want %v", index, got[index], want)
				}
			}
		})
	}
}

func TestValidateIssue(t *testing.T) {
	tests := []struct {
		name    string
		invoice Invoice
		wantErr bool
	}{
		{name: "positive total", invoice: Invoice{TotalMinor: 1500, Lines: []InvoiceLine{{AmountMinor: 1500}}}},
		{name: "no lines", invoice: Invoice{TotalMinor: 0}, wantErr: true},
		{name: "zero total", invoice: Invoice{TotalMinor: 0, Lines: []InvoiceLine{{AmountMinor: 0}}}, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateIssue(test.invoice)
			if !test.wantErr {
				if err != nil {
					t.Fatalf("valid issue rejected: %v", err)
				}
				return
			}
			if got := declaredCode(err); got != "billing.invoice.line_required" {
				t.Fatalf("code = %q, want billing.invoice.line_required", got)
			}
		})
	}
}

func TestStatusValid(t *testing.T) {
	for _, status := range []Status{StatusDraft, StatusIssued, StatusPartiallyPaid, StatusPaid, StatusVoid} {
		if !status.Valid() {
			t.Errorf("status %q is declared but not valid", status)
		}
	}
	if Status("submitted").Valid() {
		t.Fatal("an undeclared status must not be valid")
	}
}

func TestCanTransition(t *testing.T) {
	allowed := map[[2]Status]bool{
		{StatusDraft, StatusIssued}: true,
		{StatusDraft, StatusVoid}:   true,
		{StatusIssued, StatusVoid}:  true,
	}
	statuses := []Status{StatusDraft, StatusIssued, StatusPartiallyPaid, StatusPaid, StatusVoid}
	checked, permitted := 0, 0
	for _, from := range statuses {
		for _, to := range statuses {
			checked++
			got := CanTransition(from, to)
			if got {
				permitted++
			}
			if want := allowed[[2]Status{from, to}]; got != want {
				t.Errorf("CanTransition(%q, %q) = %v, want %v", from, to, got, want)
			}
		}
	}
	if checked != len(statuses)*len(statuses) {
		t.Fatalf("checked %d transition pairs, want %d", checked, len(statuses)*len(statuses))
	}
	if permitted != len(allowed) {
		t.Fatalf("allowed transitions = %d, want %d", permitted, len(allowed))
	}
}
