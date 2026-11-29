//go:build integration

package postgres

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
)

func testPool(t *testing.T) *Pool {
	t.Helper()
	dsn := config.Load(os.Environ()).String("ERP_TEST_DSN", "")
	if dsn == "" {
		t.Skip("ERP_TEST_DSN is not set; integration tests need a migrated database")
	}
	pool, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestStatementTimeoutIsClassified(t *testing.T) {
	pool := testPool(t)
	err := NewTxManager(pool).Run(context.Background(), ReadCommitted, func(ctx context.Context, q Querier) error {
		if _, setErr := q.Exec(ctx, "set local statement_timeout = 1"); setErr != nil {
			return setErr
		}
		_, sleepErr := q.Exec(ctx, "select pg_sleep(0.05)")
		return sleepErr
	})
	if err == nil {
		t.Fatal("the statement was not cancelled")
	}
	mapped := MapError(err)
	if IsLockTimeout(mapped) {
		t.Fatal("a cancelled statement was reported as a lock wait")
	}
	if !IsStatementTimeout(mapped) {
		t.Fatalf("statement timeout not recognised: %v", mapped)
	}
	var classified *errs.Error
	if !errors.As(mapped, &classified) || classified.Code != "request.timeout" {
		t.Fatalf("statement timeout code = %v, want request.timeout", classified)
	}
	if errs.KindOf(mapped) != errs.KindUnavailable {
		t.Fatalf("kind = %s, want unavailable", errs.KindOf(mapped))
	}
}
