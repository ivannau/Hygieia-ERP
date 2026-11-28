// Package postgres owns the connection pool, transaction boundaries, and
// driver-error mapping. Modules receive a Querier and never open a transaction
// of their own.
package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// Querier is the subset of pgx a repository uses. Both a pool and a transaction
// satisfy it, so the same repository code runs inside or outside a transaction
// without knowing which one it has.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Pool wraps a pgx pool so the rest of the tree never imports pgx directly.
type Pool struct {
	pool *pgxpool.Pool
}

// Open parses the DSN, pins the session to UTC, and verifies connectivity.
func Open(ctx context.Context, dsn string) (*Pool, error) {
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errs.Wrap(errs.KindInvalid, "storage.dsn_invalid", "database URL is invalid", err)
	}
	config.ConnConfig.RuntimeParams["timezone"] = "UTC"
	config.ConnConfig.RuntimeParams["application_name"] = "hygieia-erp"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, errs.Wrap(errs.KindUnavailable, "storage.pool_failed", "cannot create the connection pool", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, errs.Wrap(errs.KindUnavailable, "storage.unreachable", "database did not answer", err)
	}
	return &Pool{pool: pool}, nil
}

// Close releases every connection.
func (p *Pool) Close() { p.pool.Close() }

// Querier returns the transactional querier for direct reads.
func (p *Pool) Querier() Querier { return p.pool }

// Ping verifies the database answers.
func (p *Pool) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }

// IsNoRows reports whether err came from a query that matched no row.
func IsNoRows(err error) bool { return err != nil && isNoRows(err) }
