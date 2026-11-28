// Package contracts is the only public surface of Hygieia-ERP.
//
// Everything outside contracts/ and kit/ is internal: the Go compiler keeps
// those packages unreachable from outside this repository. Third-party modules
// depend on this package, so every type here is an API commitment.
package contracts

import (
	"context"
	"io/fs"
)

// Module is the service-provider contract every ERP module implements.
//
// It is the single deliberate exception to "interfaces belong to the consumer":
// the registry needs one uniform shape, exactly like database/sql/driver. Ports
// used to consume another module's behaviour stay declared by the caller.
type Module interface {
	// ID is the stable module identifier used in Requires, permission keys,
	// event types, and the schema name. Never rename it after a release.
	ID() string

	// Schema is the PostgreSQL schema this module owns exclusively.
	Schema() string

	// Requires lists module IDs that must be present and started first.
	Requires() []string

	// Migrations returns the module's embedded migration files.
	Migrations() fs.FS

	// Permissions declares what this module contributes to the permission
	// registry. A module never edits the registry directly.
	Permissions() []Permission

	// Routes declares the HTTP surface. The router is owned by the platform.
	Routes() []Route

	// Subscriptions declares the domain events this module consumes.
	Subscriptions() []Subscription

	// Start begins background work and must return promptly.
	Start(ctx context.Context) error

	// Stop drains background work. It must be safe to call after Start failed.
	Stop(ctx context.Context) error
}
