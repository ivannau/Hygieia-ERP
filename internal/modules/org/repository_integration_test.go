//go:build integration

package org

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

func testPool(t *testing.T) *postgres.Pool {
	t.Helper()
	dsn := config.Load(os.Environ()).String("ERP_TEST_DSN", "")
	if dsn == "" {
		t.Skip("ERP_TEST_DSN is not set; integration tests need a migrated database")
	}
	pool, err := postgres.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestCompanyLifecycle(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	company := &Company{ID: ids.New().New(), Code: "C-" + ids.New().New()[:10], Name: "Original"}
	t.Cleanup(func() {
		if _, err := pool.Querier().Exec(context.Background(), "delete from org.company where id = $1", company.ID); err != nil {
			t.Logf("cleanup: %v", err)
		}
	})

	if err := repository.CreateCompany(ctx, pool.Querier(), company); err != nil {
		t.Fatalf("create: %v", err)
	}
	if company.Version != 1 {
		t.Fatalf("version = %d, want 1", company.Version)
	}

	loaded, err := repository.GetCompany(ctx, pool.Querier(), company.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if loaded.Code != company.Code || loaded.Version != 1 {
		t.Fatalf("loaded = %+v", loaded)
	}

	loaded.Name = "Renamed"
	if err := repository.UpdateCompany(ctx, pool.Querier(), loaded); err != nil {
		t.Fatalf("update: %v", err)
	}
	if loaded.Version != 2 {
		t.Fatalf("version = %d, want 2", loaded.Version)
	}
}

func TestCompanyUpdateRejectsStaleVersion(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	company := &Company{ID: ids.New().New(), Code: "C-" + ids.New().New()[:10], Name: "Original"}
	t.Cleanup(func() {
		if _, err := pool.Querier().Exec(context.Background(), "delete from org.company where id = $1", company.ID); err != nil {
			t.Logf("cleanup: %v", err)
		}
	})
	if err := repository.CreateCompany(ctx, pool.Querier(), company); err != nil {
		t.Fatalf("create: %v", err)
	}

	winner := &Company{ID: company.ID, Code: company.Code, Name: "Winner", Version: 1}
	if err := repository.UpdateCompany(ctx, pool.Querier(), winner); err != nil {
		t.Fatalf("first update: %v", err)
	}
	stale := &Company{ID: company.ID, Code: company.Code, Name: "Stale", Version: 1}
	err := repository.UpdateCompany(ctx, pool.Querier(), stale)
	if !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("err = %v, want ErrVersionConflict", err)
	}
}

func TestCompanyConcurrentUpdatesApplyOnce(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	company := &Company{ID: ids.New().New(), Code: "C-" + ids.New().New()[:10], Name: "Original"}
	t.Cleanup(func() {
		if _, err := pool.Querier().Exec(context.Background(), "delete from org.company where id = $1", company.ID); err != nil {
			t.Logf("cleanup: %v", err)
		}
	})
	if err := repository.CreateCompany(ctx, pool.Querier(), company); err != nil {
		t.Fatalf("create: %v", err)
	}

	const writers = 8
	results := make([]error, writers)
	var group sync.WaitGroup
	for index := 0; index < writers; index++ {
		group.Add(1)
		go func(position int) {
			defer group.Done()
			candidate := &Company{ID: company.ID, Code: company.Code, Name: fmt.Sprintf("writer-%d", position), Version: 1}
			results[position] = repository.UpdateCompany(ctx, pool.Querier(), candidate)
		}(index)
	}
	group.Wait()

	succeeded, conflicted := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrVersionConflict):
			conflicted++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if succeeded != 1 || conflicted != writers-1 {
		t.Fatalf("succeeded = %d, conflicted = %d, want 1 and %d", succeeded, conflicted, writers-1)
	}

	final, err := repository.GetCompany(ctx, pool.Querier(), company.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Version != 2 {
		t.Fatalf("final version = %d, want 2", final.Version)
	}
}

func TestFacilityKeepsTimezone(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	company := &Company{ID: ids.New().New(), Code: "C-" + ids.New().New()[:10], Name: "Holder"}
	if err := repository.CreateCompany(ctx, pool.Querier(), company); err != nil {
		t.Fatalf("create company: %v", err)
	}
	facility := &Facility{
		ID:        ids.New().New(),
		CompanyID: company.ID,
		Code:      "F-" + ids.New().New()[:10],
		Name:      "Cabang",
		Timezone:  "Asia/Makassar",
	}
	t.Cleanup(func() {
		if _, err := pool.Querier().Exec(context.Background(), "delete from org.facility where id = $1", facility.ID); err != nil {
			t.Logf("cleanup facility: %v", err)
		}
		if _, err := pool.Querier().Exec(context.Background(), "delete from org.company where id = $1", company.ID); err != nil {
			t.Logf("cleanup company: %v", err)
		}
	})
	if err := repository.CreateFacility(ctx, pool.Querier(), facility); err != nil {
		t.Fatalf("create facility: %v", err)
	}
	loaded, err := repository.GetFacility(ctx, pool.Querier(), facility.ID)
	if err != nil {
		t.Fatalf("get facility: %v", err)
	}
	if loaded.Timezone != "Asia/Makassar" {
		t.Fatalf("timezone = %q", loaded.Timezone)
	}
}

func deleteCompanyRow(t *testing.T, pool *postgres.Pool, id string) {
	t.Helper()
	if _, err := pool.Querier().Exec(context.Background(), "delete from org.company where id = $1", id); err != nil {
		t.Logf("cleanup company %s: %v", id, err)
	}
}

func companyRowCountByCode(t *testing.T, pool *postgres.Pool, code string) int {
	t.Helper()
	rows, err := pool.Querier().Query(context.Background(), "select id from org.company where code = $1", code)
	if err != nil {
		t.Fatalf("count companies: %v", err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan company: %v", err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("count companies: %v", err)
	}
	return count
}
