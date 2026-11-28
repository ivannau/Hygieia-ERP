//go:build integration

package party

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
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

func TestPartyLifecycle(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	value := &Party{
		ID:          ids.New().New(),
		CompanyID:   "company-test",
		FacilityID:  "facility-test",
		Kind:        Person,
		DisplayName: "Budi",
		ExternalRef: "ext-" + ids.New().New()[:10],
	}
	t.Cleanup(func() {
		if _, err := pool.Querier().Exec(context.Background(), "delete from party.party where id = $1", value.ID); err != nil {
			t.Logf("cleanup: %v", err)
		}
	})

	if err := repository.Create(ctx, pool.Querier(), value); err != nil {
		t.Fatalf("create: %v", err)
	}
	if value.Version != 1 {
		t.Fatalf("version = %d, want 1", value.Version)
	}

	loaded, err := repository.Get(ctx, pool.Querier(), value.CompanyID, value.FacilityID, value.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if loaded.DisplayName != "Budi" || loaded.ExternalRef != value.ExternalRef {
		t.Fatalf("loaded = %+v", loaded)
	}

	loaded.DisplayName = "Budi Santoso"
	if err := repository.Update(ctx, pool.Querier(), loaded); err != nil {
		t.Fatalf("update: %v", err)
	}
	if loaded.Version != 2 {
		t.Fatalf("version = %d, want 2", loaded.Version)
	}
}

func TestPartyExternalRefIsUniquePerCompany(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	externalRef := "ext-" + ids.New().New()[:10]
	first := &Party{ID: ids.New().New(), CompanyID: "company-unique", FacilityID: "facility-a", Kind: Person, DisplayName: "First", ExternalRef: externalRef}
	second := &Party{ID: ids.New().New(), CompanyID: "company-unique", FacilityID: "facility-b", Kind: Person, DisplayName: "Second", ExternalRef: externalRef}
	t.Cleanup(func() {
		for _, id := range []string{first.ID, second.ID} {
			if _, err := pool.Querier().Exec(context.Background(), "delete from party.party where id = $1", id); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
	})
	if err := repository.Create(ctx, pool.Querier(), first); err != nil {
		t.Fatalf("first create: %v", err)
	}
	err := repository.Create(ctx, pool.Querier(), second)
	if errs.KindOf(err) != errs.KindConflict {
		t.Fatalf("err = %v, want a conflict", err)
	}
}

func TestPartyUpdateRejectsStaleVersion(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	value := &Party{ID: ids.New().New(), CompanyID: "company-stale", FacilityID: "facility-stale", Kind: Person, DisplayName: "Original"}
	t.Cleanup(func() {
		if _, err := pool.Querier().Exec(context.Background(), "delete from party.party where id = $1", value.ID); err != nil {
			t.Logf("cleanup: %v", err)
		}
	})
	if err := repository.Create(ctx, pool.Querier(), value); err != nil {
		t.Fatalf("create: %v", err)
	}
	winner := &Party{ID: value.ID, CompanyID: value.CompanyID, FacilityID: value.FacilityID, Kind: Person, DisplayName: "Winner", Version: 1}
	if err := repository.Update(ctx, pool.Querier(), winner); err != nil {
		t.Fatalf("first update: %v", err)
	}
	stale := &Party{ID: value.ID, CompanyID: value.CompanyID, FacilityID: value.FacilityID, Kind: Person, DisplayName: "Stale", Version: 1}
	if err := repository.Update(ctx, pool.Querier(), stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("err = %v, want ErrVersionConflict", err)
	}
}
