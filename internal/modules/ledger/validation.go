package ledger

import (
	"math"
	"strconv"
	"strings"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// ValidateAccount checks the fields a create request controls and reports every
// failing field at once. It is pure: no I/O, no clock, no database.
func ValidateAccount(account Account) error {
	var fields []errs.Field
	if strings.TrimSpace(account.Code) == "" {
		fields = append(fields, errs.Field{Pointer: "/code", Code: "ledger.account.code_required"})
	}
	if strings.TrimSpace(account.Name) == "" {
		fields = append(fields, errs.Field{Pointer: "/name", Code: "ledger.account.name_required"})
	}
	if !account.Kind.Valid() {
		fields = append(fields, errs.Field{Pointer: "/kind", Code: "ledger.account.kind_invalid"})
	}
	if len(fields) == 0 {
		return nil
	}
	return errs.WithFields(ErrValidation, fields...)
}

// ValidateFiscalPeriod checks a period label: four digits, a hyphen, and a month
// from 01 to 12. It is pure.
func ValidateFiscalPeriod(period string) error {
	if validPeriod(period) {
		return nil
	}
	return errs.WithFields(ErrValidation, errs.Field{Pointer: "/period", Code: "ledger.period.format_invalid"})
}

// ValidateJournal checks a posting: required source references, at least two
// lines, exactly one positive debit or credit on every line in non-negative
// minor units, one currency across the lines, and equal debit and credit totals.
// It reports every failing member at once. It is pure: no I/O and no database.
func ValidateJournal(journal Journal) error {
	var fields []errs.Field
	if strings.TrimSpace(journal.Source) == "" {
		fields = append(fields, errs.Field{Pointer: "/source", Code: "ledger.journal.source_required"})
	}
	if strings.TrimSpace(journal.SourceID) == "" {
		fields = append(fields, errs.Field{Pointer: "/source_id", Code: "ledger.journal.source_id_required"})
	}
	if len(journal.Lines) < 2 {
		fields = append(fields, errs.Field{Pointer: "/lines", Code: "ledger.journal.lines_required"})
	}
	var debitTotal, creditTotal int64
	currency := ""
	for index, line := range journal.Lines {
		pointer := indexPointer("lines", index)
		if strings.TrimSpace(line.AccountID) == "" {
			fields = append(fields, errs.Field{Pointer: pointer + "/account_id", Code: "ledger.journal.account_required"})
		}
		if line.DebitMinor < 0 {
			fields = append(fields, errs.Field{Pointer: pointer + "/debit_minor", Code: "ledger.journal.debit_invalid"})
		}
		if line.CreditMinor < 0 {
			fields = append(fields, errs.Field{Pointer: pointer + "/credit_minor", Code: "ledger.journal.credit_invalid"})
		}
		// The schema enforces the same exclusive-or; reporting it here keeps a
		// rejected posting out of the database and names the offending line.
		if (line.DebitMinor == 0) == (line.CreditMinor == 0) {
			fields = append(fields, errs.Field{Pointer: pointer, Code: "ledger.journal.line_unbalanced"})
		}
		if line.DebitMinor >= 0 {
			if debitTotal > math.MaxInt64-line.DebitMinor {
				fields = append(fields, errs.Field{Pointer: pointer + "/debit_minor", Code: "ledger.journal.total_invalid"})
			} else {
				debitTotal += line.DebitMinor
			}
		}
		if line.CreditMinor >= 0 {
			if creditTotal > math.MaxInt64-line.CreditMinor {
				fields = append(fields, errs.Field{Pointer: pointer + "/credit_minor", Code: "ledger.journal.total_invalid"})
			} else {
				creditTotal += line.CreditMinor
			}
		}
		// Exactly one currency applies to the whole journal so the balanced
		// totals are meaningful.
		lineCurrency := strings.TrimSpace(line.Currency)
		switch {
		case lineCurrency == "":
			fields = append(fields, errs.Field{Pointer: pointer + "/currency", Code: "ledger.journal.currency_required"})
		case currency == "":
			currency = lineCurrency
		case lineCurrency != currency:
			fields = append(fields, errs.Field{Pointer: pointer + "/currency", Code: "ledger.journal.currency_mismatch"})
		}
	}
	if debitTotal != creditTotal {
		fields = append(fields, errs.Field{Pointer: "/lines", Code: "ledger.journal.unbalanced"})
	}
	if len(fields) == 0 {
		return nil
	}
	return errs.WithFields(ErrValidation, fields...)
}

// validPeriod reports whether the label is a four-digit year, a hyphen, and a
// month from 01 to 12.
func validPeriod(period string) bool {
	if len(period) != 7 || period[4] != '-' {
		return false
	}
	for index := 0; index < len(period); index++ {
		if index == 4 {
			continue
		}
		if period[index] < '0' || period[index] > '9' {
			return false
		}
	}
	month := int(period[5]-'0')*10 + int(period[6]-'0')
	return month >= 1 && month <= 12
}

// indexPointer builds the JSON Pointer of one element of a request array.
func indexPointer(array string, index int) string {
	return "/" + array + "/" + strconv.Itoa(index)
}
