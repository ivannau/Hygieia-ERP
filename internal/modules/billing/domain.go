package billing

import "time"

// Status is where an invoice sits in its lifecycle.
type Status string

// The declared invoice lifecycle. Draft is editable and issuable, issued is
// frozen for editing and may still be voided, and void is terminal. Partially
// paid and paid are declared by the schema for the payment-posting change that
// has not landed yet; this slice never produces them.
const (
	// StatusDraft is editable and the only status that may be issued.
	StatusDraft Status = "draft"
	// StatusIssued is frozen for editing and may still be voided.
	StatusIssued Status = "issued"
	// StatusPartiallyPaid is declared by the schema; payment posting is planned.
	StatusPartiallyPaid Status = "partially_paid"
	// StatusPaid is declared by the schema; payment posting is planned.
	StatusPaid Status = "paid"
	// StatusVoid is terminal.
	StatusVoid Status = "void"
)

// Valid reports whether the status is one of the declared lifecycle states.
func (s Status) Valid() bool {
	switch s {
	case StatusDraft, StatusIssued, StatusPartiallyPaid, StatusPaid, StatusVoid:
		return true
	default:
		return false
	}
}

// Invoice is one aggregate: a header and its lines. The tenant scope supplies
// the company and facility, and Version is the entity tag a conditional request
// presents. The billing schema records created_at but no updated_at, so the row
// version is the only change marker.
type Invoice struct {
	ID           string
	Version      int64
	CompanyID    string
	FacilityID   string
	EncounterRef string
	PayerCode    string
	Status       Status
	Currency     string
	TotalMinor   int64
	IssuedAt     *time.Time
	CreatedAt    time.Time
	Lines        []InvoiceLine
}

// InvoiceLine is one charge on an invoice. Amounts are integer minor units in
// the invoice currency. The schema carries no line number and no description:
// a read orders lines by their server identifier, which the generator issues in
// the submitted request order.
type InvoiceLine struct {
	ID          string
	Version     int64
	InvoiceID   string
	ChargeID    string
	AmountMinor int64
	Currency    string
}
