package party

import (
	"errors"
	"testing"
)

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
	if err := Validate(badKind); !errors.Is(err, ErrKindInvalid) {
		t.Fatalf("err = %v, want ErrKindInvalid", err)
	}

	noName := validParty()
	noName.DisplayName = "  "
	if err := Validate(noName); !errors.Is(err, ErrDisplayNameRequired) {
		t.Fatalf("err = %v, want ErrDisplayNameRequired", err)
	}
}
