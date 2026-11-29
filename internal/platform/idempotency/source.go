// Package idempotency owns the platform's idempotency records: claim, verdict,
// completion, and the retention sweep. It holds no HTTP types.
package idempotency

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Source is the platform's own migration source. It is not a contracts.Module:
// the platform schema is the sanctioned carve-out for cross-cutting state.
type Source struct{}

// NewSource returns the platform migration source.
func NewSource() Source { return Source{} }

// ID returns the migration owner identifier.
func (Source) ID() string { return "platform" }

// Schema returns the schema this source owns.
func (Source) Schema() string { return "platform" }

// Migrations returns the embedded platform migrations.
func (Source) Migrations() fs.FS {
	sub, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		// panic-ok: embedded migrations are compiled in; a bad path is a build defect.
		panic("idempotency: embedded migrations: " + err.Error())
	}
	return sub
}
