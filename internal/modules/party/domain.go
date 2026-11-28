// Package party owns the shared identity master: persons and organisations with
// no clinical meaning. A clinical identity is bound through an external
// reference and never copied into this schema.
package party

import "time"

// Kind is the only classification a party carries.
type Kind string

const (
	// Person is a natural person.
	Person Kind = "person"
	// Organization is a legal entity.
	Organization Kind = "organization"
)

// Valid reports whether the kind is one of the two supported values.
func (k Kind) Valid() bool { return k == Person || k == Organization }

// Party is one identity record.
type Party struct {
	ID          string
	CompanyID   string
	FacilityID  string
	Kind        Kind
	DisplayName string
	ExternalRef string
	Version     int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}
