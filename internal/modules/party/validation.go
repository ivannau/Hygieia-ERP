package party

import (
	"strings"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// Validate checks the fields the caller controls and reports every failing
// field at once. It is pure.
func Validate(value Party) error {
	if strings.TrimSpace(value.CompanyID) == "" || strings.TrimSpace(value.FacilityID) == "" {
		return ErrScopeRequired
	}
	var fields []errs.Field
	if !value.Kind.Valid() {
		fields = append(fields, errs.Field{Pointer: "/kind", Code: "party.kind_invalid"})
	}
	if strings.TrimSpace(value.DisplayName) == "" {
		fields = append(fields, errs.Field{Pointer: "/display_name", Code: "party.display_name_required"})
	}
	if len(fields) == 0 {
		return nil
	}
	return errs.WithFields(ErrValidation, fields...)
}
