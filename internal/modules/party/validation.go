package party

import "strings"

// Validate checks the fields the caller controls. It is pure.
func Validate(value Party) error {
	if strings.TrimSpace(value.CompanyID) == "" || strings.TrimSpace(value.FacilityID) == "" {
		return ErrScopeRequired
	}
	if !value.Kind.Valid() {
		return ErrKindInvalid
	}
	if strings.TrimSpace(value.DisplayName) == "" {
		return ErrDisplayNameRequired
	}
	return nil
}
