package claims

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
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
	service := NewService(NewRepository(), nil, ids.New(), nil)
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
	service := NewService(NewRepository(), nil, ids.New(), nil)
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
	service := NewService(NewRepository(), nil, ids.New(), nil)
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

// TestServiceTransitionTimeUsesInjectedClock pins R-GO-005 for the lifecycle
// timestamps: the service reads the supplied clock and normalises it to UTC.
func TestServiceTransitionTimeUsesInjectedClock(t *testing.T) {
	instant := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	service := NewService(NewRepository(), nil, ids.New(), clock.Fixed{T: instant})
	if got := service.transitionTime(); !got.Equal(instant) || got.Location() != time.UTC {
		t.Fatalf("transition time = %v (%v), want %v in UTC", got, got.Location(), instant)
	}
	zoned := NewService(NewRepository(), nil, ids.New(), clock.Fixed{T: instant.In(time.FixedZone("UTC+7", 7*60*60))})
	if got := zoned.transitionTime(); !got.Equal(instant) || got.Location() != time.UTC {
		t.Fatalf("zoned transition time = %v (%v), want %v in UTC", got, got.Location(), instant)
	}
}

// TestNewServiceDefaultsToSystemClock pins the nil-clock fallback so wiring that
// omits a clock never reads a zero time.
func TestNewServiceDefaultsToSystemClock(t *testing.T) {
	service := NewService(NewRepository(), nil, ids.New(), nil)
	if _, ok := service.clock.(clock.System); !ok {
		t.Fatalf("clock = %T, want clock.System", service.clock)
	}
	fixed := clock.Fixed{T: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	if _, ok := NewService(NewRepository(), nil, ids.New(), fixed).clock.(clock.Fixed); !ok {
		t.Fatal("an injected clock was replaced by the system clock")
	}
}

func TestValidateSubmission(t *testing.T) {
	withLine := Claim{ClaimedMinor: 1000, Lines: []ClaimLine{{AmountMinor: 1000}}}
	tests := []struct {
		name     string
		claim    Claim
		primary  bool
		wantCode string
	}{
		{name: "ready", claim: withLine, primary: true},
		{name: "no primary diagnosis", claim: withLine, primary: false, wantCode: "claims.claim.diagnosis_required"},
		{name: "no lines", claim: Claim{}, primary: true, wantCode: "claims.claim.line_required"},
		{name: "zero total", claim: Claim{Lines: []ClaimLine{{}}}, primary: true, wantCode: "claims.claim.line_required"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateSubmission(test.claim, test.primary)
			if test.wantCode == "" {
				if err != nil {
					t.Fatalf("valid submission rejected: %v", err)
				}
				return
			}
			if got := declaredCode(err); got != test.wantCode {
				t.Fatalf("code = %q, want %q", got, test.wantCode)
			}
		})
	}
}

func TestValidateDecision(t *testing.T) {
	claim := Claim{ClaimedMinor: 1000}
	tests := []struct {
		name        string
		decision    Decision
		approved    *int64
		wantCode    string
		wantPointer string
	}{
		{name: "accepted within claimed", decision: DecisionAccepted, approved: int64Pointer(1000)},
		{name: "accepted at zero", decision: DecisionAccepted, approved: int64Pointer(0)},
		{name: "rejected without approved", decision: DecisionRejected},
		{name: "unknown decision", decision: Decision("paid"), wantCode: "claims.claim.validation_failed", wantPointer: "/decision"},
		{name: "accepted without approved", decision: DecisionAccepted, wantCode: "claims.claim.validation_failed", wantPointer: "/approved_minor"},
		{name: "accepted above claimed", decision: DecisionAccepted, approved: int64Pointer(1001), wantCode: "claims.claim.approved_exceeds_claim", wantPointer: "/approved_minor"},
		{name: "accepted negative", decision: DecisionAccepted, approved: int64Pointer(-1), wantCode: "claims.claim.validation_failed", wantPointer: "/approved_minor"},
		{name: "rejected with approved", decision: DecisionRejected, approved: int64Pointer(1), wantCode: "claims.claim.validation_failed", wantPointer: "/approved_minor"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateDecision(claim, test.decision, test.approved)
			if test.wantCode == "" {
				if err != nil {
					t.Fatalf("valid decision rejected: %v", err)
				}
				return
			}
			if got := declaredCode(err); got != test.wantCode {
				t.Fatalf("code = %q, want %q", got, test.wantCode)
			}
			fields := fieldFailures(err)
			if len(fields) != 1 || fields[0].Pointer != test.wantPointer {
				t.Fatalf("fields = %+v, want pointer %q", fields, test.wantPointer)
			}
		})
	}
}
