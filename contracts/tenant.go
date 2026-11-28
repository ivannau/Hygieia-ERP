package contracts

// TenantScope is the company and facility a request acts in. Every row a module
// writes carries it and every query is scoped by it; there is no implicit
// default facility.
type TenantScope struct {
	CompanyID  string `json:"company_id"`
	FacilityID string `json:"facility_id"`
}

// Valid reports whether both identifiers are present. A command without a scope
// must fail closed rather than write unscoped data.
func (t TenantScope) Valid() bool {
	return t.CompanyID != "" && t.FacilityID != ""
}
