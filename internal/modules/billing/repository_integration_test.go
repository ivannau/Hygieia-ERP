//go:build integration

package billing

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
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

// uniqueScope returns a tenant pair no other test run shares.
func uniqueScope(name string) (string, string) {
	generator := ids.New()
	return "company-" + name + "-" + generator.New(), "facility-" + name + "-" + generator.New()
}

func testScopeFor(companyID, facilityID string) contracts.TenantScope {
	return contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
}

// newInvoiceFixture builds a draft invoice that passes validation.
func newInvoiceFixture(companyID, facilityID string) *Invoice {
	generator := ids.New()
	return &Invoice{
		ID:           generator.New(),
		CompanyID:    companyID,
		FacilityID:   facilityID,
		EncounterRef: "encounter-1",
		PayerCode:    "BPJS",
		Status:       StatusDraft,
		Currency:     "IDR",
		TotalMinor:   1500000,
		Lines: []InvoiceLine{
			{ID: generator.New(), ChargeID: "charge-1", AmountMinor: 1250000, Currency: "IDR"},
			{ID: generator.New(), ChargeID: "charge-2", AmountMinor: 250000, Currency: "IDR"},
		},
	}
}

// freshLineIDs gives a candidate invoice's lines new identities so an update
// inserts them without colliding with the rows it replaces.
func freshLineIDs(invoice *Invoice) {
	generator := ids.New()
	for index := range invoice.Lines {
		invoice.Lines[index].ID = generator.New()
	}
}

// invoiceGuard is the invoice identity and version that guards one lifecycle
// transition.
func invoiceGuard(invoice *Invoice, version int64) *Invoice {
	return &Invoice{
		ID:         invoice.ID,
		Version:    version,
		CompanyID:  invoice.CompanyID,
		FacilityID: invoice.FacilityID,
	}
}

func invoiceCursor(invoice *Invoice) (string, string) {
	return invoice.CreatedAt.UTC().Format(time.RFC3339Nano), invoice.ID
}

func TestInvoiceLifecycle(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("lifecycle")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	invoice := newInvoiceFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
		t.Fatalf("create: %v", err)
	}
	if invoice.Version != 1 || invoice.CreatedAt.IsZero() {
		t.Fatalf("created invoice = version %d created %v", invoice.Version, invoice.CreatedAt)
	}

	loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if loaded.EncounterRef != "encounter-1" || loaded.PayerCode != "BPJS" || loaded.Status != StatusDraft {
		t.Fatalf("loaded = %+v", loaded)
	}
	if loaded.TotalMinor != 1500000 || loaded.IssuedAt != nil {
		t.Fatalf("loaded amounts = %d/%v", loaded.TotalMinor, loaded.IssuedAt)
	}
	if len(loaded.Lines) != 2 || loaded.Lines[0].ChargeID != "charge-1" || loaded.Lines[1].ChargeID != "charge-2" {
		t.Fatalf("loaded lines = %+v", loaded.Lines)
	}

	listed, err := repository.List(ctx, pool.Querier(), companyID, facilityID, 10, "", "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != invoice.ID || listed[0].TotalMinor != 1500000 {
		t.Fatalf("listed = %+v", listed)
	}
	if len(listed[0].Lines) != 0 {
		t.Fatalf("list carried lines: %+v", listed[0].Lines)
	}

	replacement := &Invoice{
		ID:           invoice.ID,
		Version:      loaded.Version,
		CompanyID:    companyID,
		FacilityID:   facilityID,
		EncounterRef: "encounter-2",
		PayerCode:    "BPJS",
		Status:       StatusDraft,
		Currency:     "IDR",
		TotalMinor:   500000,
		Lines: []InvoiceLine{
			{ID: ids.New().New(), ChargeID: "charge-3", AmountMinor: 500000, Currency: "IDR"},
		},
	}
	if err := repository.Update(ctx, pool.Querier(), replacement); err != nil {
		t.Fatalf("update: %v", err)
	}
	if replacement.Version != 2 {
		t.Fatalf("updated version = %d, want 2", replacement.Version)
	}

	updated, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
	if err != nil {
		t.Fatalf("get updated: %v", err)
	}
	if updated.Version != 2 || updated.EncounterRef != "encounter-2" || updated.TotalMinor != 500000 {
		t.Fatalf("updated = %+v", updated)
	}
	if len(updated.Lines) != 1 || updated.Lines[0].ChargeID != "charge-3" {
		t.Fatalf("updated lines = %+v", updated.Lines)
	}
	if updated.Lines[0].ID == loaded.Lines[0].ID {
		t.Fatal("line replacement kept the old line id")
	}
}

func TestInvoiceUpdateRejectsStaleVersion(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("update-stale")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	invoice := newInvoiceFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
		t.Fatalf("create: %v", err)
	}

	winner := newInvoiceFixture(companyID, facilityID)
	winner.ID = invoice.ID
	winner.Version = 1
	winner.TotalMinor = 1000
	winner.Lines = []InvoiceLine{{ID: ids.New().New(), ChargeID: "charge-9", AmountMinor: 1000, Currency: "IDR"}}
	if err := repository.Update(ctx, pool.Querier(), winner); err != nil {
		t.Fatalf("first update: %v", err)
	}

	stale := newInvoiceFixture(companyID, facilityID)
	stale.ID = invoice.ID
	stale.Version = 1
	freshLineIDs(stale)
	if err := repository.Update(ctx, pool.Querier(), stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale update err = %v, want ErrVersionConflict", err)
	}

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Version != 2 || final.TotalMinor != 1000 || len(final.Lines) != 1 || final.Lines[0].ChargeID != "charge-9" {
		t.Fatalf("final invoice = %+v", final)
	}
}

func TestInvoiceUpdateRejectsNonDraft(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("update-status")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	invoice := newInvoiceFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
		t.Fatalf("create: %v", err)
	}
	markInvoiceIssued(t, pool, invoice.ID)

	candidate := newInvoiceFixture(companyID, facilityID)
	candidate.ID = invoice.ID
	candidate.Version = 1
	freshLineIDs(candidate)
	if err := repository.Update(ctx, pool.Querier(), candidate); !errors.Is(err, ErrStatusConflict) {
		t.Fatalf("non-draft update err = %v, want ErrStatusConflict", err)
	}

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Status != StatusIssued || final.Version != 1 {
		t.Fatalf("final = %+v", final)
	}
	if len(final.Lines) != 2 || final.Lines[0].ID != invoice.Lines[0].ID {
		t.Fatalf("lines changed on a rejected update: %+v", final.Lines)
	}
}

// TestInvoiceUpdateConflictPrecedence pins version-first precedence: a stored
// version that differs from the caller's is 412 even when the status also
// forbids the mutation, and 409 is reserved for a current version in the wrong
// status.
func TestInvoiceUpdateConflictPrecedence(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()

	t.Run("draft and stale version", func(t *testing.T) {
		companyID, facilityID := uniqueScope("precedence-draft-stale")
		t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })
		invoice := newInvoiceFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
			t.Fatalf("create: %v", err)
		}
		winner := newInvoiceFixture(companyID, facilityID)
		winner.ID = invoice.ID
		winner.Version = 1
		freshLineIDs(winner)
		if err := repository.Update(ctx, pool.Querier(), winner); err != nil {
			t.Fatalf("first update: %v", err)
		}
		stale := newInvoiceFixture(companyID, facilityID)
		stale.ID = invoice.ID
		stale.Version = 1
		freshLineIDs(stale)
		if err := repository.Update(ctx, pool.Querier(), stale); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("draft stale err = %v, want ErrVersionConflict", err)
		}
	})

	t.Run("issued and current version", func(t *testing.T) {
		companyID, facilityID := uniqueScope("precedence-issued-current")
		t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })
		invoice := newInvoiceFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
			t.Fatalf("create: %v", err)
		}
		markInvoiceIssued(t, pool, invoice.ID)
		candidate := newInvoiceFixture(companyID, facilityID)
		candidate.ID = invoice.ID
		candidate.Version = 1
		freshLineIDs(candidate)
		if err := repository.Update(ctx, pool.Querier(), candidate); !errors.Is(err, ErrStatusConflict) {
			t.Fatalf("issued current err = %v, want ErrStatusConflict", err)
		}
	})

	t.Run("issued and stale version", func(t *testing.T) {
		companyID, facilityID := uniqueScope("precedence-issued-stale")
		t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })
		invoice := newInvoiceFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
			t.Fatalf("create: %v", err)
		}
		winner := newInvoiceFixture(companyID, facilityID)
		winner.ID = invoice.ID
		winner.Version = 1
		freshLineIDs(winner)
		if err := repository.Update(ctx, pool.Querier(), winner); err != nil {
			t.Fatalf("first update: %v", err)
		}
		markInvoiceIssued(t, pool, invoice.ID)
		stale := newInvoiceFixture(companyID, facilityID)
		stale.ID = invoice.ID
		stale.Version = 1
		freshLineIDs(stale)
		if err := repository.Update(ctx, pool.Querier(), stale); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("issued stale err = %v, want ErrVersionConflict", err)
		}
	})
}

// TestInvoiceIssueTransition drives draft -> issued: the guarded update bumps the
// version and stamps the supplied instant, and refuses a stale version or a
// wrong status at the current version.
func TestInvoiceIssueTransition(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("issue")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	invoice := newInvoiceFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
		t.Fatalf("create: %v", err)
	}
	issuedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	version, err := repository.Issue(ctx, pool.Querier(), invoiceGuard(invoice, 1), issuedAt)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if version != 2 {
		t.Fatalf("version = %d, want 2", version)
	}
	loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if loaded.Version != 2 || loaded.Status != StatusIssued {
		t.Fatalf("issued invoice = %+v", loaded)
	}
	if loaded.IssuedAt == nil || !loaded.IssuedAt.Equal(issuedAt) {
		t.Fatalf("issued_at = %v, want %v", loaded.IssuedAt, issuedAt)
	}
	if loaded.TotalMinor != 1500000 || len(loaded.Lines) != 2 {
		t.Fatalf("issued invoice lines = %+v total = %d", loaded.Lines, loaded.TotalMinor)
	}

	if _, err := repository.Issue(ctx, pool.Querier(), invoiceGuard(invoice, 1), issuedAt); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale issue err = %v, want ErrVersionConflict", err)
	}
	if _, err := repository.Issue(ctx, pool.Querier(), invoiceGuard(invoice, 2), issuedAt); !errors.Is(err, ErrStatusConflict) {
		t.Fatalf("current non-draft issue err = %v, want ErrStatusConflict", err)
	}
}

// TestInvoiceVoidTransition drives draft -> void and issued -> void: the guarded
// update bumps the version, keeps issued_at when the invoice was issued, and
// refuses a stale version or a wrong status at the current version.
func TestInvoiceVoidTransition(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("void")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	issuedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	t.Run("draft", func(t *testing.T) {
		invoice := newInvoiceFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
			t.Fatalf("create: %v", err)
		}
		version, err := repository.Void(ctx, pool.Querier(), invoiceGuard(invoice, 1))
		if err != nil {
			t.Fatalf("void: %v", err)
		}
		if version != 2 {
			t.Fatalf("version = %d, want 2", version)
		}
		loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if loaded.Status != StatusVoid || loaded.Version != 2 || loaded.IssuedAt != nil {
			t.Fatalf("void invoice = %+v", loaded)
		}
		if _, err := repository.Void(ctx, pool.Querier(), invoiceGuard(invoice, 1)); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("stale void err = %v, want ErrVersionConflict", err)
		}
		if _, err := repository.Void(ctx, pool.Querier(), invoiceGuard(invoice, 2)); !errors.Is(err, ErrStatusConflict) {
			t.Fatalf("current terminal void err = %v, want ErrStatusConflict", err)
		}
	})

	t.Run("issued keeps issued_at", func(t *testing.T) {
		invoice := newInvoiceFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
			t.Fatalf("create: %v", err)
		}
		if _, err := repository.Issue(ctx, pool.Querier(), invoiceGuard(invoice, 1), issuedAt); err != nil {
			t.Fatalf("issue: %v", err)
		}
		version, err := repository.Void(ctx, pool.Querier(), invoiceGuard(invoice, 2))
		if err != nil {
			t.Fatalf("void issued: %v", err)
		}
		if version != 3 {
			t.Fatalf("version = %d, want 3", version)
		}
		loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if loaded.Status != StatusVoid || loaded.Version != 3 {
			t.Fatalf("void issued invoice = %+v", loaded)
		}
		if loaded.IssuedAt == nil || !loaded.IssuedAt.Equal(issuedAt) {
			t.Fatalf("void cleared issued_at: %v", loaded.IssuedAt)
		}
	})

	t.Run("paid is not voidable", func(t *testing.T) {
		invoice := newInvoiceFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
			t.Fatalf("create: %v", err)
		}
		markInvoicePaid(t, pool, invoice.ID)
		if _, err := repository.Void(ctx, pool.Querier(), invoiceGuard(invoice, 1)); !errors.Is(err, ErrStatusConflict) {
			t.Fatalf("paid void err = %v, want ErrStatusConflict", err)
		}
	})
}

func TestInvoiceDuplicateCharge(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()

	t.Run("service rejects before writing", func(t *testing.T) {
		companyID, facilityID := uniqueScope("duplicate-service")
		t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })
		service := NewService(repository, pool.Querier(), ids.New(), clock.Fixed{})
		_, err := service.Create(ctx, pool.Querier(), testScopeFor(companyID, facilityID), Input{
			PayerCode: "BPJS",
			Currency:  "IDR",
			Lines: []LineInput{
				{ChargeID: "charge-1", AmountMinor: 100, Currency: "IDR"},
				{ChargeID: "charge-1", AmountMinor: 200, Currency: "IDR"},
			},
		})
		if got := declaredCode(err); got != "billing.invoice.validation_failed" {
			t.Fatalf("code = %q, want billing.invoice.validation_failed", got)
		}
		fields := fieldFailures(err)
		want := errs.Field{Pointer: "/lines/1/charge_id", Code: "billing.invoice.charge_duplicate"}
		if len(fields) != 1 || fields[0] != want {
			t.Fatalf("fields = %+v, want %+v", fields, want)
		}
		if got := invoiceRowCount(t, pool, companyID, facilityID); got != 0 {
			t.Fatalf("invoice rows = %d, want 0", got)
		}
	})

	t.Run("unique constraint maps to charge conflict", func(t *testing.T) {
		companyID, facilityID := uniqueScope("duplicate-db")
		t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })
		invoice := newInvoiceFixture(companyID, facilityID)
		invoice.Lines[1].ChargeID = invoice.Lines[0].ChargeID
		err := repository.Create(ctx, pool.Querier(), invoice)
		if !errors.Is(err, ErrChargeConflict) {
			t.Fatalf("duplicate charge err = %v, want ErrChargeConflict", err)
		}
		var classified *errs.Error
		if !errors.As(err, &classified) || classified.Code != "billing.invoice.charge_conflict" {
			t.Fatalf("code = %v, want billing.invoice.charge_conflict", classified)
		}
	})
}

// TestInvoiceWriteCollisionMapsToDeclaredError proves a unique-constraint
// violation on the header is reported as the declared billing error, never as
// storage.*.
func TestInvoiceWriteCollisionMapsToDeclaredError(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("collision")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	invoice := newInvoiceFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
		t.Fatalf("create: %v", err)
	}
	duplicate := newInvoiceFixture(companyID, facilityID)
	duplicate.ID = invoice.ID
	err := repository.Create(ctx, pool.Querier(), duplicate)
	if !errors.Is(err, ErrWriteConflict) {
		t.Fatalf("duplicate create err = %v, want ErrWriteConflict", err)
	}
	var classified *errs.Error
	if !errors.As(err, &classified) || classified.Code != "billing.invoice.write_conflict" {
		t.Fatalf("duplicate create code = %v, want billing.invoice.write_conflict", classified)
	}
}

// TestInvoiceTotalComputationAndOverflow proves the service computes the stored
// total from the lines and rejects a sum that would overflow int64 before any
// row is written.
func TestInvoiceTotalComputationAndOverflow(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()

	companyID, facilityID := uniqueScope("total")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })
	service := NewService(repository, pool.Querier(), ids.New(), clock.Fixed{})
	created, err := service.Create(ctx, pool.Querier(), testScopeFor(companyID, facilityID), Input{
		PayerCode: "BPJS",
		Currency:  "IDR",
		Lines: []LineInput{
			{ChargeID: "charge-1", AmountMinor: 1250000, Currency: "IDR"},
			{ChargeID: "charge-2", AmountMinor: 250000, Currency: "IDR"},
		},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.TotalMinor != 1500000 {
		t.Fatalf("total = %d, want 1500000", created.TotalMinor)
	}
	loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if loaded.TotalMinor != 1500000 {
		t.Fatalf("stored total = %d, want 1500000", loaded.TotalMinor)
	}

	overflowCompanyID, overflowFacilityID := uniqueScope("total-overflow")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, overflowCompanyID, overflowFacilityID) })
	_, err = service.Create(ctx, pool.Querier(), testScopeFor(overflowCompanyID, overflowFacilityID), Input{
		PayerCode: "BPJS",
		Currency:  "IDR",
		Lines: []LineInput{
			{ChargeID: "charge-1", AmountMinor: 9223372036854775807, Currency: "IDR"},
			{ChargeID: "charge-2", AmountMinor: 1, Currency: "IDR"},
		},
	})
	if got := declaredCode(err); got != "billing.invoice.validation_failed" {
		t.Fatalf("overflow code = %q, want billing.invoice.validation_failed", got)
	}
	fields := fieldFailures(err)
	if len(fields) != 1 || fields[0].Code != "billing.invoice.amount_total_invalid" {
		t.Fatalf("overflow fields = %+v", fields)
	}
	if got := invoiceRowCount(t, pool, overflowCompanyID, overflowFacilityID); got != 0 {
		t.Fatalf("overflow wrote %d invoice rows, want 0", got)
	}
}

func TestInvoiceCrossTenantIsolation(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("tenant-a")
	otherCompanyID, otherFacilityID := uniqueScope("tenant-b")
	t.Cleanup(func() {
		deleteInvoicesForScope(t, pool, companyID, facilityID)
		deleteInvoicesForScope(t, pool, otherCompanyID, otherFacilityID)
	})

	invoice := newInvoiceFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := repository.Get(ctx, pool.Querier(), otherCompanyID, otherFacilityID, invoice.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant get err = %v, want ErrNotFound", err)
	}
	candidate := newInvoiceFixture(otherCompanyID, otherFacilityID)
	candidate.ID = invoice.ID
	candidate.Version = 1
	if err := repository.Update(ctx, pool.Querier(), candidate); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant update err = %v, want ErrNotFound", err)
	}
	foreign := &Invoice{ID: invoice.ID, Version: 1, CompanyID: otherCompanyID, FacilityID: otherFacilityID}
	if _, err := repository.Issue(ctx, pool.Querier(), foreign, time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant issue err = %v, want ErrNotFound", err)
	}
	if _, err := repository.Void(ctx, pool.Querier(), foreign); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant void err = %v, want ErrNotFound", err)
	}
	other, err := repository.List(ctx, pool.Querier(), otherCompanyID, otherFacilityID, 10, "", "")
	if err != nil {
		t.Fatalf("cross-tenant list: %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("cross-tenant list = %+v, want empty", other)
	}
	own, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
	if err != nil {
		t.Fatalf("own get: %v", err)
	}
	if own.Version != 1 || own.Status != StatusDraft {
		t.Fatalf("cross-tenant writes changed the invoice: %+v", own)
	}
}

func TestInvoiceListKeysetPagination(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("keyset")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	for index := 0; index < 5; index++ {
		invoice := newInvoiceFixture(companyID, facilityID)
		invoice.PayerCode = fmt.Sprintf("PAYER-%d", index)
		if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
			t.Fatalf("create %d: %v", index, err)
		}
	}

	seen := make([]Invoice, 0, 5)
	afterCreatedAt, afterID := "", ""
	for page := 0; page < 4; page++ {
		values, err := repository.List(ctx, pool.Querier(), companyID, facilityID, 2, afterCreatedAt, afterID)
		if err != nil {
			t.Fatalf("list page %d: %v", page, err)
		}
		if len(values) == 0 {
			break
		}
		seen = append(seen, values...)
		last := values[len(values)-1]
		afterCreatedAt, afterID = invoiceCursor(&last)
	}
	if len(seen) != 5 {
		t.Fatalf("listed %d invoices, want 5", len(seen))
	}
	idsSeen := make(map[string]bool, len(seen))
	for index, invoice := range seen {
		if idsSeen[invoice.ID] {
			t.Fatalf("invoice %s listed twice", invoice.ID)
		}
		idsSeen[invoice.ID] = true
		if index == 0 {
			continue
		}
		previous := seen[index-1]
		if invoice.CreatedAt.After(previous.CreatedAt) {
			t.Fatalf("invoice %s created after %s but listed later", invoice.ID, previous.ID)
		}
		if invoice.CreatedAt.Equal(previous.CreatedAt) && invoice.ID >= previous.ID {
			t.Fatalf("ties are not ordered by id descending: %s then %s", previous.ID, invoice.ID)
		}
	}
}

// TestInvoiceConcurrentUpdatesApplyOnce runs eight updates against one draft
// invoice at the same current version: exactly one wins, the rest are stale
// preconditions, and the invoice ends at one version with the winner's lines.
func TestInvoiceConcurrentUpdatesApplyOnce(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("concurrent-update")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	invoice := newInvoiceFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
		t.Fatalf("create: %v", err)
	}

	const writers = 8
	candidates := make([]*Invoice, writers)
	results := make([]error, writers)
	var group sync.WaitGroup
	for position := 0; position < writers; position++ {
		candidate := newInvoiceFixture(companyID, facilityID)
		candidate.ID = invoice.ID
		candidate.Version = 1
		candidate.PayerCode = fmt.Sprintf("PAYER-%d", position)
		candidate.TotalMinor = 1000
		candidate.Lines = []InvoiceLine{
			{ID: ids.New().New(), ChargeID: fmt.Sprintf("charge-%d", position), AmountMinor: 1000, Currency: "IDR"},
		}
		candidates[position] = candidate
		group.Add(1)
		go func(position int) {
			defer group.Done()
			results[position] = repository.Update(ctx, pool.Querier(), candidates[position])
		}(position)
	}
	group.Wait()

	winner := -1
	conflicted := 0
	for position, err := range results {
		switch {
		case err == nil:
			winner = position
		case errors.Is(err, ErrVersionConflict):
			conflicted++
		default:
			t.Fatalf("writer %d error = %v", position, err)
		}
	}
	if winner < 0 {
		t.Fatal("no writer succeeded")
	}
	if conflicted != writers-1 {
		t.Fatalf("conflicted = %d, want %d", conflicted, writers-1)
	}

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Version != 2 {
		t.Fatalf("final version = %d, want 2", final.Version)
	}
	if final.PayerCode != candidates[winner].PayerCode {
		t.Fatalf("final payer = %q, want %q", final.PayerCode, candidates[winner].PayerCode)
	}
	if len(final.Lines) != 1 || final.Lines[0].ChargeID != candidates[winner].Lines[0].ChargeID {
		t.Fatalf("final lines = %+v, want writer %d's lines", final.Lines, winner)
	}
}

// TestInvoiceConcurrentIssuesApplyOnce runs eight issues against one draft
// invoice at the same current version: exactly one wins, the rest are stale
// preconditions, and the invoice is issued once at one version.
func TestInvoiceConcurrentIssuesApplyOnce(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("concurrent-issue")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	invoice := newInvoiceFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
		t.Fatalf("create: %v", err)
	}

	const writers = 8
	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	instants := make([]time.Time, writers)
	results := make([]error, writers)
	var group sync.WaitGroup
	for position := 0; position < writers; position++ {
		instants[position] = base.Add(time.Duration(position) * time.Minute)
		group.Add(1)
		go func(position int) {
			defer group.Done()
			_, results[position] = repository.Issue(ctx, pool.Querier(), invoiceGuard(invoice, 1), instants[position])
		}(position)
	}
	group.Wait()

	winner := -1
	conflicted := 0
	for position, err := range results {
		switch {
		case err == nil:
			winner = position
		case errors.Is(err, ErrVersionConflict):
			conflicted++
		default:
			t.Fatalf("writer %d error = %v", position, err)
		}
	}
	if winner < 0 {
		t.Fatal("no writer succeeded")
	}
	if conflicted != writers-1 {
		t.Fatalf("conflicted = %d, want %d", conflicted, writers-1)
	}

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Status != StatusIssued || final.Version != 2 {
		t.Fatalf("final invoice = %+v", final)
	}
	if final.IssuedAt == nil || !final.IssuedAt.Equal(instants[winner]) {
		t.Fatalf("issued_at = %v, want writer %d's %v", final.IssuedAt, winner, instants[winner])
	}
}

// TestInvoiceConcurrentVoidsApplyOnce runs eight voids against one draft invoice
// at the same current version: exactly one wins, the rest are stale
// preconditions, and the invoice is void once at one version.
func TestInvoiceConcurrentVoidsApplyOnce(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("concurrent-void")
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	invoice := newInvoiceFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), invoice); err != nil {
		t.Fatalf("create: %v", err)
	}

	const writers = 8
	results := make([]error, writers)
	var group sync.WaitGroup
	for position := 0; position < writers; position++ {
		group.Add(1)
		go func(position int) {
			defer group.Done()
			_, results[position] = repository.Void(ctx, pool.Querier(), invoiceGuard(invoice, 1))
		}(position)
	}
	group.Wait()

	succeeded, conflicted := 0, 0
	for position, err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrVersionConflict):
			conflicted++
		default:
			t.Fatalf("writer %d error = %v", position, err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful voids = %d, want 1", succeeded)
	}
	if conflicted != writers-1 {
		t.Fatalf("stale voids = %d, want %d", conflicted, writers-1)
	}

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, invoice.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Status != StatusVoid || final.Version != 2 {
		t.Fatalf("final invoice = %+v", final)
	}
}

// markInvoiceIssued moves an invoice out of draft without bumping its version,
// so the update status guard can be exercised on a current version.
func markInvoiceIssued(t *testing.T, pool *postgres.Pool, id string) {
	t.Helper()
	if _, err := pool.Querier().Exec(context.Background(),
		"update billing.invoice set status = 'issued', issued_at = now() where id = $1", id); err != nil {
		t.Fatalf("mark issued: %v", err)
	}
}

// markInvoicePaid records the schema's paid state directly, so the void status
// guard can be exercised on a state this slice does not produce.
func markInvoicePaid(t *testing.T, pool *postgres.Pool, id string) {
	t.Helper()
	if _, err := pool.Querier().Exec(context.Background(),
		"update billing.invoice set status = 'paid' where id = $1", id); err != nil {
		t.Fatalf("mark paid: %v", err)
	}
}

// invoiceRowCount counts the invoices recorded in one tenant scope.
func invoiceRowCount(t *testing.T, pool *postgres.Pool, companyID, facilityID string) int {
	t.Helper()
	rows, err := pool.Querier().Query(context.Background(), `
		select id from billing.invoice
		 where company_id = $1 and facility_id = $2`, companyID, facilityID)
	if err != nil {
		t.Fatalf("count invoices: %v", err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan invoice: %v", err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("count invoices: %v", err)
	}
	return count
}

// deleteInvoicesForScope removes the rows one integration test created: the
// lines first, then the invoice headers. The billing tables are mutable, so this
// cleanup is allowed.
func deleteInvoicesForScope(t *testing.T, pool *postgres.Pool, companyID, facilityID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Querier().Exec(ctx, `
		delete from billing.invoice_line
		 where invoice_id in (select id from billing.invoice where company_id = $1 and facility_id = $2)`,
		companyID, facilityID); err != nil {
		t.Logf("cleanup invoice lines: %v", err)
	}
	if _, err := pool.Querier().Exec(ctx, "delete from billing.invoice where company_id = $1 and facility_id = $2",
		companyID, facilityID); err != nil {
		t.Logf("cleanup invoices: %v", err)
	}
}
