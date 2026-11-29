package billing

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
		PayerCode: "BPJS",
		Currency:  "IDR",
		Lines: []LineInput{
			{ChargeID: "charge-1", AmountMinor: 1250000, Currency: "IDR"},
			{ChargeID: "charge-2", AmountMinor: 250000, Currency: "IDR"},
		},
	}
}

func TestBuildLinesAssignsIdentifiersAndTotal(t *testing.T) {
	service := NewService(NewRepository(), nil, ids.New(), nil)
	lines, total, err := service.buildLines(serviceInput())
	if err != nil {
		t.Fatalf("build lines: %v", err)
	}
	if total != 1500000 {
		t.Fatalf("total = %d, want 1500000", total)
	}
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(lines))
	}
	if lines[0].ID == "" || lines[1].ID == "" || lines[0].ID == lines[1].ID {
		t.Fatalf("line identifiers = %q and %q, want two distinct server ids", lines[0].ID, lines[1].ID)
	}
	if lines[0].ChargeID != "charge-1" || lines[1].AmountMinor != 250000 {
		t.Fatalf("lines = %+v", lines)
	}
}

func TestCreateRejectsTotalOverflow(t *testing.T) {
	service := NewService(NewRepository(), nil, ids.New(), nil)
	input := serviceInput()
	input.Lines = []LineInput{
		{ChargeID: "charge-1", AmountMinor: math.MaxInt64, Currency: "IDR"},
		{ChargeID: "charge-2", AmountMinor: 1, Currency: "IDR"},
	}
	_, err := service.Create(context.Background(), nil, testScope(), input)
	if got := declaredCode(err); got != "billing.invoice.validation_failed" {
		t.Fatalf("code = %q, want billing.invoice.validation_failed", got)
	}
	fields := fieldFailures(err)
	if len(fields) != 1 || fields[0].Pointer != "/lines/1/amount_minor" || fields[0].Code != "billing.invoice.amount_total_invalid" {
		t.Fatalf("fields = %+v", fields)
	}
}

func TestCreateRejectsDuplicateChargeBeforeWriting(t *testing.T) {
	service := NewService(NewRepository(), nil, ids.New(), nil)
	input := serviceInput()
	input.Lines[1].ChargeID = "charge-1"
	_, err := service.Create(context.Background(), nil, testScope(), input)
	if got := declaredCode(err); got != "billing.invoice.validation_failed" {
		t.Fatalf("code = %q, want billing.invoice.validation_failed", got)
	}
	want := errs.Field{Pointer: "/lines/1/charge_id", Code: "billing.invoice.charge_duplicate"}
	fields := fieldFailures(err)
	if len(fields) != 1 || fields[0] != want {
		t.Fatalf("fields = %+v, want %+v", fields, want)
	}
}

// TestServiceTransitionTimeUsesInjectedClock pins R-GO-005 for the issue
// instant: the service reads the supplied clock and normalises it to UTC.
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
