package claims

import (
	"context"
	"math"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
)

func serviceInput() Input {
	return Input{
		PatientPartyID: "party-1",
		PayerCode:      "BPJS",
		ServiceStart:   "2026-11-01",
		ServiceEnd:     "2026-11-03",
		Currency:       "IDR",
		Lines: []LineInput{
			{CodeSystem: "INA-CBG", Code: "K-1-10-0", AmountMinor: 1250000, Currency: "IDR"},
		},
	}
}

func TestCreateRejectsMalformedServiceDates(t *testing.T) {
	service := NewService(NewRepository(), nil, ids.New())
	input := serviceInput()
	input.ServiceStart = "2026-02-30"
	input.ServiceEnd = "not-a-date"
	_, err := service.Create(context.Background(), nil, testScope(), input)
	if got := declaredCode(err); got != "claims.claim.validation_failed" {
		t.Fatalf("code = %q, want claims.claim.validation_failed", got)
	}
	fields := fieldFailures(err)
	want := []errs.Field{
		{Pointer: "/service_start", Code: "claims.claim.service_start_invalid"},
		{Pointer: "/service_end", Code: "claims.claim.service_end_invalid"},
	}
	if len(fields) != len(want) {
		t.Fatalf("fields = %+v, want %+v", fields, want)
	}
	for index := range want {
		if fields[index] != want[index] {
			t.Fatalf("fields = %+v, want %+v", fields, want)
		}
	}
}

func TestCreateReportsMissingServiceDatesAsRequired(t *testing.T) {
	service := NewService(NewRepository(), nil, ids.New())
	input := serviceInput()
	input.ServiceStart = ""
	input.ServiceEnd = ""
	_, err := service.Create(context.Background(), nil, testScope(), input)
	fields := fieldFailures(err)
	codes := make(map[string]bool, len(fields))
	for _, field := range fields {
		codes[field.Code] = true
	}
	if !codes["claims.claim.service_start_required"] || !codes["claims.claim.service_end_required"] {
		t.Fatalf("fields = %+v", fields)
	}
}

func TestCreateRejectsClaimedTotalOverflow(t *testing.T) {
	service := NewService(NewRepository(), nil, ids.New())
	input := serviceInput()
	input.Lines = []LineInput{
		{CodeSystem: "INA-CBG", Code: "K-1-10-0", AmountMinor: math.MaxInt64, Currency: "IDR"},
		{CodeSystem: "INA-CBG", Code: "K-1-10-1", AmountMinor: 1, Currency: "IDR"},
	}
	_, err := service.Create(context.Background(), nil, testScope(), input)
	if got := declaredCode(err); got != "claims.claim.validation_failed" {
		t.Fatalf("code = %q, want claims.claim.validation_failed", got)
	}
	fields := fieldFailures(err)
	if len(fields) != 1 || fields[0].Pointer != "/lines/1/amount_minor" || fields[0].Code != "claims.claim.amount_total_invalid" {
		t.Fatalf("fields = %+v", fields)
	}
}
