// Package pgstore implements migrate.Store on PostgreSQL. The ledger lives in
// the platform schema because it belongs to no domain module.
package pgstore

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/ivannau/hygieia-erp/internal/platform/migrate"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const ensureLedgerSQL = `
create schema if not exists platform;
create table if not exists platform.schema_migrations (
    module      text        not null,
    name        text        not null,
    applied_at  timestamptz not null default now(),
    primary key (module, name)
);`

// Store applies migrations and records them in the platform schema.
type Store struct {
	querier postgres.Querier
	tx      *postgres.TxManager
}

// New builds a store over a pool and its transaction manager.
func New(querier postgres.Querier, tx *postgres.TxManager) *Store {
	return &Store{querier: querier, tx: tx}
}

// EnsureLedger creates the schema and ledger when they are missing.
func (s *Store) EnsureLedger(ctx context.Context) error {
	_, err := s.querier.Exec(ctx, ensureLedgerSQL, pgx.QueryExecModeSimpleProtocol)
	return err
}

// Applied returns the migration names already recorded for a source.
func (s *Store) Applied(ctx context.Context, module string) ([]string, error) {
	rows, err := s.querier.Query(ctx, `
		select name
		  from platform.schema_migrations
		 where module = $1
		 order by name`, module)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// Apply runs the migration and records it in one transaction: a failed
// migration leaves no ledger row, and a recorded migration has run.
func (s *Store) Apply(ctx context.Context, version migrate.Version) error {
	return s.tx.Run(ctx, postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		if _, err := q.Exec(ctx, version.UpSQL, pgx.QueryExecModeSimpleProtocol); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `
			insert into platform.schema_migrations (module, name)
			values ($1, $2)`, version.Module, version.Name)
		return err
	})
}
