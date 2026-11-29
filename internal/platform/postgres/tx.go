package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

// Isolation selects the transaction isolation level for one unit of work.
type Isolation int

const (
	// ReadCommitted is the default: sufficient with an optimistic version guard.
	ReadCommitted Isolation = iota
	// Serializable is for money and stock, where write skew is unacceptable.
	Serializable
)

func (i Isolation) level() pgx.TxIsoLevel {
	if i == Serializable {
		return pgx.Serializable
	}
	return pgx.ReadCommitted
}

// TxFunc is one unit of work. It must only touch the database through q: the
// manager may run it more than once after a serialization failure.
type TxFunc func(ctx context.Context, q Querier) error

// TxManager opens one transaction per unit of work and retries only the
// failures that are safe to retry.
type TxManager struct {
	pool      *Pool
	attempts  int
	baseDelay time.Duration
}

// NewTxManager returns a manager with a bounded retry budget.
func NewTxManager(pool *Pool) *TxManager {
	return &TxManager{pool: pool, attempts: 3, baseDelay: 5 * time.Millisecond}
}

// Run executes fn in one transaction. A serialization failure or deadlock is
// retried with linear backoff; every other error is returned immediately.
func (m *TxManager) Run(ctx context.Context, isolation Isolation, fn TxFunc) error {
	var lastErr error
	for attempt := 0; attempt < m.attempts; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, m.baseDelay*time.Duration(attempt)); err != nil {
				return err
			}
		}
		err := m.runOnce(ctx, isolation, fn)
		if err == nil {
			return nil
		}
		lastErr = err
		if !Retryable(err) {
			return err
		}
	}
	return retryExhausted(lastErr)
}

// retryExhausted classifies a unit of work that outlived the retry budget. The
// public code is service.unavailable so no storage code reaches a client; the
// last driver error stays wrapped for logs.
func retryExhausted(lastErr error) error {
	return errs.Wrap(errs.KindUnavailable, "service.unavailable", "The transaction could not be completed; retry later.", lastErr)
}

func (m *TxManager) runOnce(ctx context.Context, isolation Isolation, fn TxFunc) error {
	tx, err := m.pool.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: isolation.level()})
	if err != nil {
		return MapError(err)
	}
	if err := fn(ctx, tx); err != nil {
		// ignore-ok: the unit of work already failed; rollback errors add nothing.
		_ = tx.Rollback(ctx)
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return MapError(err)
	}
	return nil
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
