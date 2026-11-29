package idempotency

import (
	"context"
	"log/slog"
	"time"

	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const (
	sweepBatch  = 512
	sweepBudget = 5 * time.Minute
)

// Sweeper redacts expired responses and purges tombstones. Both loops are
// bounded, set-based, and safe to run from two workers.
type Sweeper struct {
	tx     *postgres.TxManager
	repo   *Repository
	clock  clock.Clock
	logger *slog.Logger
}

// NewSweeper wires the sweep.
func NewSweeper(tx *postgres.TxManager, repo *Repository, clk clock.Clock, logger *slog.Logger) *Sweeper {
	return &Sweeper{tx: tx, repo: repo, clock: clk, logger: logger}
}

// Run sweeps immediately, then once per interval until the context ends.
func (s *Sweeper) Run(ctx context.Context, interval time.Duration) {
	s.sweepOnce(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sweepOnce(ctx)
		}
	}
}

// SweepOnce performs one bounded pass and reports what it changed.
func (s *Sweeper) SweepOnce(ctx context.Context) (int64, int64, error) {
	started := s.clock.Now()
	var tombstoned, purged int64
	for {
		if s.clock.Now().Sub(started) > sweepBudget {
			break
		}
		count, err := s.tombstone(ctx)
		if err != nil {
			return tombstoned, purged, err
		}
		tombstoned += count
		if count < sweepBatch {
			break
		}
	}
	for {
		if s.clock.Now().Sub(started) > sweepBudget {
			break
		}
		count, err := s.purge(ctx)
		if err != nil {
			return tombstoned, purged, err
		}
		purged += count
		if count < sweepBatch {
			break
		}
	}
	return tombstoned, purged, nil
}

func (s *Sweeper) tombstone(ctx context.Context) (int64, error) {
	var count int64
	err := s.tx.Run(ctx, postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		changed, err := s.repo.TombstoneBatch(ctx, q, sweepBatch)
		count = changed
		return err
	})
	return count, err
}

func (s *Sweeper) purge(ctx context.Context) (int64, error) {
	var count int64
	err := s.tx.Run(ctx, postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		changed, err := s.repo.PurgeBatch(ctx, q, sweepBatch)
		count = changed
		return err
	})
	return count, err
}

func (s *Sweeper) sweepOnce(ctx context.Context) {
	tombstoned, purged, err := s.SweepOnce(ctx)
	if err != nil {
		s.logger.Error("idempotency sweep failed", "error", err)
		return
	}
	s.logger.Info("idempotency sweep", "tombstoned", tombstoned, "purged", purged)
}
