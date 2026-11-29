package claims

import (
	"errors"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/kit/temporal"
)

// claimFixture is a claim that passes every check, so each case changes one
// field to isolate the rule it exercises.
func claimFixture() Claim {
	return Claim{
		CompanyID:      "company-1",
		FacilityID:     "facility-1",
		PatientPartyID: "party-1",
		PayerCode:      "BPJS",
		ServiceStart:   temporal.Date{Year: 2026, Month: 11, Day: 1},
		ServiceEnd:     temporal.Date{Year: 2026, Month: 11, Day: 3},
		Currency:       "IDR",
		Lines: []ClaimLine{
			{LineNo: 1, CodeSystem: "INA-CBG", Code: "K-1-10-0", AmountMinor: 1250000, Currency: "IDR"},
			{LineNo: 2, CodeSystem: "INA-CBG", Code: "K-1-10-1", AmountMinor: 250000, Currency: "IDR"},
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

func TestValidateClaim(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Claim)
		want   []errs.Field
	}{
		{
			name:   "valid claim",
			mutate: func(*Claim) {},
		},
		{
			name:   "one day service period",
			mutate: func(claim *Claim) { claim.ServiceEnd = claim.ServiceStart },
		},
		{
			name:   "zero line amount",
			mutate: func(claim *Claim) { claim.Lines[0].AmountMinor = 0 },
		},
		{
			name:   "missing company",
			mutate: func(claim *Claim) { claim.CompanyID = " " },
			want:   []errs.Field{{Pointer: "/company_id", Code: "claims.claim.company_required"}},
		},
		{
			name:   "missing facility",
			mutate: func(claim *Claim) { claim.FacilityID = "" },
			want:   []errs.Field{{Pointer: "/facility_id", Code: "claims.claim.facility_required"}},
		},
		{
			name:   "missing patient",
			mutate: func(claim *Claim) { claim.PatientPartyID = "" },
			want:   []errs.Field{{Pointer: "/patient_party_id", Code: "claims.claim.patient_required"}},
		},
		{
			name:   "missing payer",
			mutate: func(claim *Claim) { claim.PayerCode = "" },
			want:   []errs.Field{{Pointer: "/payer_code", Code: "claims.claim.payer_required"}},
		},
		{
			name:   "missing service start",
			mutate: func(claim *Claim) { claim.ServiceStart = temporal.Date{} },
			want:   []errs.Field{{Pointer: "/service_start", Code: "claims.claim.service_start_required"}},
		},
		{
			name:   "missing service end",
			mutate: func(claim *Claim) { claim.ServiceEnd = temporal.Date{} },
			want:   []errs.Field{{Pointer: "/service_end", Code: "claims.claim.service_end_required"}},
		},
		{
			name:   "service end before start",
			mutate: func(claim *Claim) { claim.ServiceEnd = temporal.Date{Year: 2026, Month: 10, Day: 31} },
			want:   []errs.Field{{Pointer: "/service_end", Code: "claims.claim.period_invalid"}},
		},
		{
			name:   "currency lower case",
			mutate: func(claim *Claim) { claim.Currency = "idr" },
			want:   []errs.Field{{Pointer: "/currency", Code: "claims.claim.currency_invalid"}},
		},
		{
			name:   "currency too short",
			mutate: func(claim *Claim) { claim.Currency = "ID" },
			want:   []errs.Field{{Pointer: "/currency", Code: "claims.claim.currency_invalid"}},
		},
		{
			name:   "currency too long",
			mutate: func(claim *Claim) { claim.Currency = "IDRX" },
			want:   []errs.Field{{Pointer: "/currency", Code: "claims.claim.currency_invalid"}},
		},
		{
			name:   "currency with a digit",
			mutate: func(claim *Claim) { claim.Currency = "ID1" },
			want:   []errs.Field{{Pointer: "/currency", Code: "claims.claim.currency_invalid"}},
		},
		{
			name:   "no lines",
			mutate: func(claim *Claim) { claim.Lines = nil },
			want:   []errs.Field{{Pointer: "/lines", Code: "claims.claim.line_required"}},
		},
		{
			name:   "line without a code system",
			mutate: func(claim *Claim) { claim.Lines[0].CodeSystem = "" },
			want:   []errs.Field{{Pointer: "/lines/0/code_system", Code: "claims.claim.code_system_required"}},
		},
		{
			name:   "line without a code",
			mutate: func(claim *Claim) { claim.Lines[0].Code = "" },
			want:   []errs.Field{{Pointer: "/lines/0/code", Code: "claims.claim.code_required"}},
		},
		{
			name:   "negative line amount",
			mutate: func(claim *Claim) { claim.Lines[0].AmountMinor = -1 },
			want:   []errs.Field{{Pointer: "/lines/0/amount_minor", Code: "claims.claim.amount_invalid"}},
		},
		{
			name:   "line currency differs from the claim",
			mutate: func(claim *Claim) { claim.Lines[1].Currency = "USD" },
			want:   []errs.Field{{Pointer: "/lines/1/currency", Code: "claims.claim.currency_mismatch"}},
		},
		{
			name: "every header field missing",
			mutate: func(claim *Claim) {
				claim.CompanyID = ""
				claim.FacilityID = ""
				claim.PatientPartyID = ""
				claim.PayerCode = ""
			},
			want: []errs.Field{
				{Pointer: "/company_id", Code: "claims.claim.company_required"},
				{Pointer: "/facility_id", Code: "claims.claim.facility_required"},
				{Pointer: "/patient_party_id", Code: "claims.claim.patient_required"},
				{Pointer: "/payer_code", Code: "claims.claim.payer_required"},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			claim := claimFixture()
			test.mutate(&claim)
			err := ValidateClaim(claim)
			if len(test.want) == 0 {
				if err != nil {
					t.Fatalf("valid claim rejected: %v", err)
				}
				return
			}
			if got := declaredCode(err); got != "claims.claim.validation_failed" {
				t.Fatalf("code = %q, want claims.claim.validation_failed", got)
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

func TestValidateClaimLeavesDiagnosesToTheirOwnEndpoint(t *testing.T) {
	claim := claimFixture()
	claim.Diagnoses = []ClaimDiagnosis{
		{System: "ICD-10", Code: "A09", Primary: true},
		{System: "ICD-10", Code: "E86", Primary: true},
	}
	if err := ValidateClaim(claim); err != nil {
		t.Fatalf("claim body rejected for a diagnosis field written by another endpoint: %v", err)
	}
}

func TestValidateDiagnoses(t *testing.T) {
	valid := []ClaimDiagnosis{
		{System: "ICD-10", Code: "A09", Sequence: 1, Primary: true},
		{System: "ICD-10", Code: "E86", Sequence: 2},
	}
	tests := []struct {
		name      string
		diagnoses []ClaimDiagnosis
		want      []errs.Field
	}{
		{
			name:      "one primary",
			diagnoses: valid,
		},
		{
			name:      "sequence assigned by the server",
			diagnoses: []ClaimDiagnosis{{System: "ICD-10", Code: "A09", Primary: true}},
		},
		{
			name:      "empty list",
			diagnoses: nil,
			want:      []errs.Field{{Pointer: "/diagnoses", Code: "claims.diagnosis.primary_required"}},
		},
		{
			name:      "no primary",
			diagnoses: []ClaimDiagnosis{{System: "ICD-10", Code: "A09"}, {System: "ICD-10", Code: "E86"}},
			want:      []errs.Field{{Pointer: "/diagnoses", Code: "claims.diagnosis.primary_required"}},
		},
		{
			name:      "two primaries",
			diagnoses: []ClaimDiagnosis{{System: "ICD-10", Code: "A09", Primary: true}, {System: "ICD-10", Code: "E86", Primary: true}},
			want:      []errs.Field{{Pointer: "/diagnoses", Code: "claims.diagnosis.primary_required"}},
		},
		{
			name:      "duplicate system and code",
			diagnoses: []ClaimDiagnosis{{System: "ICD-10", Code: "A09", Primary: true}, {System: "ICD-10", Code: "A09"}},
			want:      []errs.Field{{Pointer: "/diagnoses/1", Code: "claims.diagnosis.duplicate"}},
		},
		{
			name:      "same code under another system",
			diagnoses: []ClaimDiagnosis{{System: "ICD-10", Code: "A09", Primary: true}, {System: "SNOMED", Code: "A09"}},
		},
		{
			name:      "missing system",
			diagnoses: []ClaimDiagnosis{{Code: "A09", Primary: true}},
			want:      []errs.Field{{Pointer: "/diagnoses/0/system", Code: "claims.diagnosis.system_required"}},
		},
		{
			name:      "missing code",
			diagnoses: []ClaimDiagnosis{{System: "ICD-10", Primary: true}},
			want:      []errs.Field{{Pointer: "/diagnoses/0/code", Code: "claims.diagnosis.code_required"}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateDiagnoses(test.diagnoses)
			if len(test.want) == 0 {
				if err != nil {
					t.Fatalf("valid diagnoses rejected: %v", err)
				}
				return
			}
			if got := declaredCode(err); got != "claims.claim.validation_failed" {
				t.Fatalf("code = %q, want claims.claim.validation_failed", got)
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

func TestStatusValid(t *testing.T) {
	for _, status := range []Status{StatusDraft, StatusSubmitted, StatusAccepted, StatusRejected, StatusVoid} {
		if !status.Valid() {
			t.Errorf("status %q is declared but not valid", status)
		}
	}
	if Status("paid").Valid() {
		t.Fatal("an undeclared status must not be valid")
	}
}

func TestCanTransition(t *testing.T) {
	allowed := map[[2]Status]bool{
		{StatusDraft, StatusSubmitted}:    true,
		{StatusDraft, StatusVoid}:         true,
		{StatusSubmitted, StatusAccepted}: true,
		{StatusSubmitted, StatusRejected}: true,
	}
	statuses := []Status{StatusDraft, StatusSubmitted, StatusAccepted, StatusRejected, StatusVoid}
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
