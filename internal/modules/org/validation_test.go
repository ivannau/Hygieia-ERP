package org

import (
	"errors"
	"testing"
)

func TestValidateCompany(t *testing.T) {
	if err := ValidateCompany(Company{Code: "RS", Name: "Rumah Sakit"}); err != nil {
		t.Fatalf("valid company rejected: %v", err)
	}
	if err := ValidateCompany(Company{Name: "Rumah Sakit"}); !errors.Is(err, ErrCompanyCodeRequired) {
		t.Fatalf("err = %v, want ErrCompanyCodeRequired", err)
	}
	if err := ValidateCompany(Company{Code: "RS", Name: "   "}); !errors.Is(err, ErrCompanyNameRequired) {
		t.Fatalf("err = %v, want ErrCompanyNameRequired", err)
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
