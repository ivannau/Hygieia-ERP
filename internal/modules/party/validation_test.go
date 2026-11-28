package party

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

func validParty() Party {
	return Party{CompanyID: "c1", FacilityID: "f1", Kind: Person, DisplayName: "Budi"}
}

func TestValidate(t *testing.T) {
	if err := Validate(validParty()); err != nil {
		t.Fatalf("valid party rejected: %v", err)
	}

	noScope := validParty()
	noScope.FacilityID = ""
	if err := Validate(noScope); !errors.Is(err, ErrScopeRequired) {
		t.Fatalf("err = %v, want ErrScopeRequired", err)
	}

	badKind := validParty()
	badKind.Kind = "patient"
	if err := Validate(badKind); !hasField(err, "/kind") {
		t.Fatalf("err = %v, want a /kind field failure", err)
	}

	noName := validParty()
	noName.DisplayName = "  "
	if err := Validate(noName); !hasField(err, "/display_name") {
		t.Fatalf("err = %v, want a /display_name field failure", err)
	}
}
