package billing

import (
	"strconv"
	"strings"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// ValidateInvoice checks the header and line fields a create or update request
// controls and reports every failing field at once. The tenant scope supplies
// the company and facility, and the service computes the total, so neither is
// read from the request body. It is pure: no I/O, no clock, no database.
func ValidateInvoice(invoice Invoice) error {
	var fields []errs.Field
	if strings.TrimSpace(invoice.PayerCode) == "" {
		fields = append(fields, errs.Field{Pointer: "/payer_code", Code: "billing.invoice.payer_required"})
	}
	currencyValid := validCurrency(invoice.Currency)
	if !currencyValid {
		fields = append(fields, errs.Field{Pointer: "/currency", Code: "billing.invoice.currency_invalid"})
	}
	if len(invoice.Lines) == 0 {
		fields = append(fields, errs.Field{Pointer: "/lines", Code: "billing.invoice.line_required"})
	}
	seenCharges := make(map[string]bool, len(invoice.Lines))
	for index, line := range invoice.Lines {
		pointer := indexPointer("lines", index)
		chargeRequired := strings.TrimSpace(line.ChargeID) == ""
		if chargeRequired {
			fields = append(fields, errs.Field{Pointer: pointer + "/charge_id", Code: "billing.invoice.charge_required"})
		}
		if line.AmountMinor < 0 {
			fields = append(fields, errs.Field{Pointer: pointer + "/amount_minor", Code: "billing.invoice.amount_invalid"})
		}
		// A line is compared against the invoice currency only when that
		// currency is well formed; comparing against an invalid header adds only
		// noise.
		if currencyValid && line.Currency != invoice.Currency {
			fields = append(fields, errs.Field{Pointer: pointer + "/currency", Code: "billing.invoice.currency_mismatch"})
		}
		if !chargeRequired {
			if seenCharges[line.ChargeID] {
				fields = append(fields, errs.Field{Pointer: pointer + "/charge_id", Code: "billing.invoice.charge_duplicate"})
			}
			seenCharges[line.ChargeID] = true
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return errs.WithFields(ErrValidation, fields...)
}

// ValidateIssue checks that a draft may be issued: it has at least one line and
// a positive total. The caller loads the invoice and compares its version with
// the If-Match value first, so a stale request is a precondition failure rather
// than a validation failure. It is pure.
func ValidateIssue(invoice Invoice) error {
	if len(invoice.Lines) == 0 || invoice.TotalMinor <= 0 {
		return ErrLineRequired
	}
	return nil
}

// CanTransition reports whether the lifecycle allows a move from one status to
// another. A draft may be issued or voided, an issued invoice may be voided, and
// void is terminal.
func CanTransition(from, to Status) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	switch from {
	case StatusDraft:
		return to == StatusIssued || to == StatusVoid
	case StatusIssued:
		return to == StatusVoid
	default:
		return false
	}
}

// indexPointer builds the JSON Pointer of one element of a request array.
func indexPointer(array string, index int) string {
	return "/" + array + "/" + strconv.Itoa(index)
}

// validCurrency reports whether the code is three uppercase ASCII letters.
func validCurrency(currency string) bool {
	if len(currency) != 3 {
		return false
	}
	for index := 0; index < len(currency); index++ {
		if currency[index] < 'A' || currency[index] > 'Z' {
			return false
		}
	}
	return true
}
