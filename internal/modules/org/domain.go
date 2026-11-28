// Package org owns the company and facility structure. It is the root of the
// module graph: every other module is scoped to the company and facility it
// defines, and the facility carries the timezone that local time resolves
// against.
package org

import "time"

// Company is the accounting entity.
type Company struct {
	ID        string
	Code      string
	Name      string
	Version   int64
	CreatedAt time.Time
}

// Facility is an operating site belonging to one company.
type Facility struct {
	ID        string
	CompanyID string
	Code      string
	Name      string
	Timezone  string
	Version   int64
	CreatedAt time.Time
}
