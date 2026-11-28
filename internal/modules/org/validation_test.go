package org

import (
	"errors"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

func hasField(err error, pointer string) bool {
	var classified *errs.Error
	if !errors.As(err, &classified) {
		return false
	}
	for _, field := range classified.Fields {
		if field.Pointer == pointer {
			return true
		}
	}
	return false
}

func TestValidateCompany(t *testing.T) {
	if err := ValidateCompany(Company{Code: "RS", Name: "Rumah Sakit"}); err != nil {
		t.Fatalf("valid company rejected: %v", err)
	}

	missingCode := ValidateCompany(Company{Name: "Rumah Sakit"})
	if !hasField(missingCode, "/code") {
		t.Fatalf("err = %v, want a /code field failure", missingCode)
	}

	missingName := ValidateCompany(Company{Code: "RS", Name: "   "})
	if !hasField(missingName, "/name") {
		t.Fatalf("err = %v, want a /name field failure", missingName)
	}

	both := ValidateCompany(Company{})
	if !hasField(both, "/code") || !hasField(both, "/name") {
		t.Fatalf("err = %v, want both field failures", both)
	}
}

func TestValidateFacility(t *testing.T) {
	valid := Facility{CompanyID: "c1", Code: "F1", Name: "Cabang", Timezone: "Asia/Jakarta"}
	if err := ValidateFacility(valid); err != nil {
		t.Fatalf("valid facility rejected: %v", err)
	}
	badZone := valid
	badZone.Timezone = "UTC+7"
	if err := ValidateFacility(badZone); !errors.Is(err, ErrFacilityTimezone) {
		t.Fatalf("err = %v, want ErrFacilityTimezone", err)
	}
}
