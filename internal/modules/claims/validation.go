package claims

import (
	"strconv"
	"strings"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// ValidateClaim checks the header and line fields a create or update request
// controls and reports every failing field at once. Diagnoses are written
// through their own endpoint, so they are validated by ValidateDiagnoses. It is
// pure: no I/O, no clock, no database.
func ValidateClaim(claim Claim) error {
	var fields []errs.Field
	if strings.TrimSpace(claim.CompanyID) == "" {
		fields = append(fields, errs.Field{Pointer: "/company_id", Code: "claims.claim.company_required"})
	}
	if strings.TrimSpace(claim.FacilityID) == "" {
		fields = append(fields, errs.Field{Pointer: "/facility_id", Code: "claims.claim.facility_required"})
	}
	if strings.TrimSpace(claim.PatientPartyID) == "" {
		fields = append(fields, errs.Field{Pointer: "/patient_party_id", Code: "claims.claim.patient_required"})
	}
	if strings.TrimSpace(claim.PayerCode) == "" {
		fields = append(fields, errs.Field{Pointer: "/payer_code", Code: "claims.claim.payer_required"})
	}
	if claim.ServiceStart.IsZero() {
		fields = append(fields, errs.Field{Pointer: "/service_start", Code: "claims.claim.service_start_required"})
	}
	if claim.ServiceEnd.IsZero() {
		fields = append(fields, errs.Field{Pointer: "/service_end", Code: "claims.claim.service_end_required"})
	}
	if !claim.ServiceStart.IsZero() && !claim.ServiceEnd.IsZero() && claim.ServiceEnd.Before(claim.ServiceStart) {
		fields = append(fields, errs.Field{Pointer: "/service_end", Code: "claims.claim.period_invalid"})
	}
	currencyValid := validCurrency(claim.Currency)
	if !currencyValid {
		fields = append(fields, errs.Field{Pointer: "/currency", Code: "claims.claim.currency_invalid"})
	}
	if len(claim.Lines) == 0 {
		fields = append(fields, errs.Field{Pointer: "/lines", Code: "claims.claim.line_required"})
	}
	for index, line := range claim.Lines {
		pointer := indexPointer("lines", index)
		if strings.TrimSpace(line.CodeSystem) == "" {
			fields = append(fields, errs.Field{Pointer: pointer + "/code_system", Code: "claims.claim.code_system_required"})
		}
		if strings.TrimSpace(line.Code) == "" {
			fields = append(fields, errs.Field{Pointer: pointer + "/code", Code: "claims.claim.code_required"})
		}
		if line.AmountMinor < 0 {
			fields = append(fields, errs.Field{Pointer: pointer + "/amount_minor", Code: "claims.claim.amount_invalid"})
		}
		// A line is compared against the claim currency only when that currency
		// is well formed; comparing against an invalid header adds only noise.
		if currencyValid && line.Currency != claim.Currency {
			fields = append(fields, errs.Field{Pointer: pointer + "/currency", Code: "claims.claim.currency_mismatch"})
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return errs.WithFields(ErrValidation, fields...)
}

// ValidateDiagnoses checks a replacement diagnosis list: exactly one primary,
// a system and code on every entry, and no repeated trimmed system plus code.
// The server assigns sequence from the submitted order, so this function never
// renumbers and never trusts a client-supplied sequence. It is pure.
func ValidateDiagnoses(diagnoses []ClaimDiagnosis) error {
	var fields []errs.Field
	primaries := 0
	seen := make(map[string]bool, len(diagnoses))
	for index, diagnosis := range diagnoses {
		pointer := indexPointer("diagnoses", index)
		if diagnosis.Primary {
			primaries++
		}
		if strings.TrimSpace(diagnosis.System) == "" {
			fields = append(fields, errs.Field{Pointer: pointer + "/system", Code: "claims.diagnosis.system_required"})
		}
		if strings.TrimSpace(diagnosis.Code) == "" {
			fields = append(fields, errs.Field{Pointer: pointer + "/code", Code: "claims.diagnosis.code_required"})
		}
		key := strings.TrimSpace(diagnosis.System) + "\x00" + strings.TrimSpace(diagnosis.Code)
		if seen[key] {
			fields = append(fields, errs.Field{Pointer: pointer, Code: "claims.diagnosis.duplicate"})
		}
		seen[key] = true
	}
	if primaries != 1 {
		fields = append(fields, errs.Field{Pointer: "/diagnoses", Code: "claims.diagnosis.primary_required"})
	}
	if len(fields) == 0 {
		return nil
	}
	return errs.WithFields(ErrValidation, fields...)
}

// ValidateSubmission checks a draft claim's submission prerequisites: at least
// one line with a positive claimed total and at least one primary diagnosis. The
// caller loads the claim and asks the repository for the primary diagnosis
// inside the same transaction. It is pure.
func ValidateSubmission(claim Claim, hasPrimaryDiagnosis bool) error {
	if len(claim.Lines) == 0 || claim.ClaimedMinor <= 0 {
		return ErrLineRequired
	}
	if !hasPrimaryDiagnosis {
		return ErrDiagnosisRequired
	}
	return nil
}

// ValidateDecision checks an adjudication request against the claim it decides:
// the decision is one of the declared outcomes, accepted carries an approved
// amount within the claimed total, and rejected carries none. It reports the
// offending request member as a JSON pointer. It is pure: no I/O and no clock.
func ValidateDecision(claim Claim, decision Decision, approvedMinor *int64) error {
	if !decision.Valid() {
		return errs.WithFields(ErrValidation, errs.Field{Pointer: "/decision", Code: "claims.claim.decision_invalid"})
	}
	switch decision {
	case DecisionAccepted:
		if approvedMinor == nil {
			return errs.WithFields(ErrValidation, errs.Field{Pointer: "/approved_minor", Code: "claims.claim.approved_required"})
		}
		if *approvedMinor < 0 {
			return errs.WithFields(ErrValidation, errs.Field{Pointer: "/approved_minor", Code: "claims.claim.approved_invalid"})
		}
		if *approvedMinor > claim.ClaimedMinor {
			return errs.WithFields(ErrApprovedExceedsClaim, errs.Field{Pointer: "/approved_minor", Code: "claims.claim.approved_exceeds_claim"})
		}
	case DecisionRejected:
		if approvedMinor != nil {
			return errs.WithFields(ErrValidation, errs.Field{Pointer: "/approved_minor", Code: "claims.claim.approved_not_allowed"})
		}
	}
	return nil
}

// CanTransition reports whether the lifecycle allows a move from one status to
// another. A draft may be submitted or voided, a submitted claim may be accepted
// or rejected, and accepted, rejected, and void are terminal.
func CanTransition(from, to Status) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	switch from {
	case StatusDraft:
		return to == StatusSubmitted || to == StatusVoid
	case StatusSubmitted:
		return to == StatusAccepted || to == StatusRejected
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
