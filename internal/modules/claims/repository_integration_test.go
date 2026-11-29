//go:build integration

package claims

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kit/temporal"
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

// newClaimFixture builds a draft claim that passes validation.
func newClaimFixture(companyID, facilityID string) *Claim {
	generator := ids.New()
	return &Claim{
		ID:             generator.New(),
		CompanyID:      companyID,
		FacilityID:     facilityID,
		PatientPartyID: "party-" + generator.New(),
		PayerCode:      "BPJS",
		PayerMemberRef: "0001234567890",
		ServiceStart:   temporal.Date{Year: 2026, Month: 11, Day: 1},
		ServiceEnd:     temporal.Date{Year: 2026, Month: 11, Day: 3},
		Currency:       "IDR",
		Status:         StatusDraft,
		ClaimedMinor:   1500000,
		Lines: []ClaimLine{
			{ID: generator.New(), LineNo: 1, CodeSystem: "INA-CBG", Code: "K-1-10-0", AmountMinor: 1250000, Currency: "IDR", SourceRef: "invoice-line-1"},
			{ID: generator.New(), LineNo: 2, CodeSystem: "INA-CBG", Code: "K-1-10-1", AmountMinor: 250000, Currency: "IDR"},
		},
	}
}

func claimCursor(claim *Claim) (string, string) {
	return claim.CreatedAt.UTC().Format(time.RFC3339Nano), claim.ID
}

// freshLineIDs gives a candidate claim's lines new identities so an update
// inserts them without colliding with the rows it replaces.
func freshLineIDs(claim *Claim) {
	generator := ids.New()
	for index := range claim.Lines {
		claim.Lines[index].ID = generator.New()
	}
}

func TestClaimLifecycle(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("lifecycle")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	if claim.Version != 1 {
		t.Fatalf("version = %d, want 1", claim.Version)
	}

	loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if loaded.PatientPartyID != claim.PatientPartyID || loaded.PayerCode != "BPJS" || loaded.Status != StatusDraft {
		t.Fatalf("loaded = %+v", loaded)
	}
	if loaded.ServiceStart != claim.ServiceStart || loaded.ServiceEnd != claim.ServiceEnd {
		t.Fatalf("loaded dates = %v..%v", loaded.ServiceStart, loaded.ServiceEnd)
	}
	if loaded.ClaimedMinor != 1500000 || loaded.ApprovedMinor != nil {
		t.Fatalf("loaded amounts = %d/%v", loaded.ClaimedMinor, loaded.ApprovedMinor)
	}
	if len(loaded.Lines) != 2 || loaded.Lines[0].LineNo != 1 || loaded.Lines[1].LineNo != 2 {
		t.Fatalf("loaded lines = %+v", loaded.Lines)
	}
	if loaded.Lines[0].SourceRef != "invoice-line-1" {
		t.Fatalf("source ref = %q", loaded.Lines[0].SourceRef)
	}

	replacement := &Claim{
		ID:             claim.ID,
		Version:        loaded.Version,
		CompanyID:      companyID,
		FacilityID:     facilityID,
		PatientPartyID: "party-renamed",
		PayerCode:      "BPJS",
		ServiceStart:   temporal.Date{Year: 2026, Month: 12, Day: 1},
		ServiceEnd:     temporal.Date{Year: 2026, Month: 12, Day: 2},
		Currency:       "IDR",
		Status:         StatusDraft,
		ClaimedMinor:   500000,
		Lines: []ClaimLine{
			{ID: ids.New().New(), LineNo: 1, CodeSystem: "INA-CBG", Code: "K-2-10-0", AmountMinor: 500000, Currency: "IDR"},
		},
	}
	if err := repository.Update(ctx, pool.Querier(), replacement); err != nil {
		t.Fatalf("update: %v", err)
	}
	if replacement.Version != 2 {
		t.Fatalf("updated version = %d, want 2", replacement.Version)
	}

	updated, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get updated: %v", err)
	}
	if updated.Version != 2 || updated.PatientPartyID != "party-renamed" {
		t.Fatalf("updated = %+v", updated)
	}
	if updated.ServiceStart != (temporal.Date{Year: 2026, Month: 12, Day: 1}) {
		t.Fatalf("updated start = %v", updated.ServiceStart)
	}
	if len(updated.Lines) != 1 || updated.Lines[0].Code != "K-2-10-0" || updated.ClaimedMinor != 500000 {
		t.Fatalf("updated lines = %+v, total = %d", updated.Lines, updated.ClaimedMinor)
	}
	if updated.Lines[0].ID == loaded.Lines[0].ID {
		t.Fatal("line replacement kept the old line id")
	}
}

func TestClaimUpdateRejectsStaleVersion(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("stale")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}

	winner := newClaimFixture(companyID, facilityID)
	winner.ID = claim.ID
	winner.Version = 1
	winner.Lines[0].ID = ids.New().New()
	winner.Lines[1].ID = ids.New().New()
	if err := repository.Update(ctx, pool.Querier(), winner); err != nil {
		t.Fatalf("first update: %v", err)
	}

	stale := newClaimFixture(companyID, facilityID)
	stale.ID = claim.ID
	stale.Version = 1
	stale.Lines[0].ID = ids.New().New()
	stale.Lines[1].ID = ids.New().New()
	err := repository.Update(ctx, pool.Querier(), stale)
	if !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("err = %v, want ErrVersionConflict", err)
	}

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Version != 2 {
		t.Fatalf("final version = %d, want 2", final.Version)
	}
}

func TestClaimUpdateRejectsNonDraft(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("status")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	markClaimSubmitted(t, pool, claim.ID)

	candidate := newClaimFixture(companyID, facilityID)
	candidate.ID = claim.ID
	candidate.Version = 1
	candidate.Lines[0].ID = ids.New().New()
	candidate.Lines[1].ID = ids.New().New()
	err := repository.Update(ctx, pool.Querier(), candidate)
	if !errors.Is(err, ErrStatusConflict) {
		t.Fatalf("err = %v, want ErrStatusConflict", err)
	}

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Status != StatusSubmitted || final.Version != 1 {
		t.Fatalf("final = %+v", final)
	}
	if len(final.Lines) != 2 || final.Lines[0].ID != claim.Lines[0].ID {
		t.Fatalf("lines changed on a rejected update: %+v", final.Lines)
	}
}

// TestClaimUpdateConflictPrecedence pins R-API-004: a stored version that
// differs from the caller's is 412 even when the status also forbids the
// mutation, and 409 is reserved for a current version in the wrong status.
func TestClaimUpdateConflictPrecedence(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()

	t.Run("draft and stale version", func(t *testing.T) {
		companyID, facilityID := uniqueScope("precedence-draft-stale")
		t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })
		claim := newClaimFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
			t.Fatalf("create: %v", err)
		}
		winner := newClaimFixture(companyID, facilityID)
		winner.ID = claim.ID
		winner.Version = 1
		freshLineIDs(winner)
		if err := repository.Update(ctx, pool.Querier(), winner); err != nil {
			t.Fatalf("first update: %v", err)
		}
		stale := newClaimFixture(companyID, facilityID)
		stale.ID = claim.ID
		stale.Version = 1
		freshLineIDs(stale)
		if err := repository.Update(ctx, pool.Querier(), stale); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("draft stale err = %v, want ErrVersionConflict", err)
		}
	})

	t.Run("submitted and current version", func(t *testing.T) {
		companyID, facilityID := uniqueScope("precedence-submitted-current")
		t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })
		claim := newClaimFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
			t.Fatalf("create: %v", err)
		}
		markClaimSubmitted(t, pool, claim.ID)
		candidate := newClaimFixture(companyID, facilityID)
		candidate.ID = claim.ID
		candidate.Version = 1
		freshLineIDs(candidate)
		if err := repository.Update(ctx, pool.Querier(), candidate); !errors.Is(err, ErrStatusConflict) {
			t.Fatalf("submitted current err = %v, want ErrStatusConflict", err)
		}
	})

	t.Run("submitted and stale version", func(t *testing.T) {
		companyID, facilityID := uniqueScope("precedence-submitted-stale")
		t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })
		claim := newClaimFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
			t.Fatalf("create: %v", err)
		}
		winner := newClaimFixture(companyID, facilityID)
		winner.ID = claim.ID
		winner.Version = 1
		freshLineIDs(winner)
		if err := repository.Update(ctx, pool.Querier(), winner); err != nil {
			t.Fatalf("first update: %v", err)
		}
		markClaimSubmitted(t, pool, claim.ID)
		stale := newClaimFixture(companyID, facilityID)
		stale.ID = claim.ID
		stale.Version = 1
		freshLineIDs(stale)
		if err := repository.Update(ctx, pool.Querier(), stale); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("submitted stale err = %v, want ErrVersionConflict", err)
		}
	})
}

// TestClaimWriteCollisionMapsToDeclaredError proves a unique-constraint
// violation is reported as the declared claims error, never as storage.*.
func TestClaimWriteCollisionMapsToDeclaredError(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("collision")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}

	duplicate := newClaimFixture(companyID, facilityID)
	duplicate.ID = claim.ID
	err := repository.Create(ctx, pool.Querier(), duplicate)
	if !errors.Is(err, ErrWriteConflict) {
		t.Fatalf("duplicate create err = %v, want ErrWriteConflict", err)
	}
	var classified *errs.Error
	if !errors.As(err, &classified) || classified.Code != "claims.claim.write_conflict" {
		t.Fatalf("duplicate create code = %v, want claims.claim.write_conflict", classified)
	}

	other := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), other); err != nil {
		t.Fatalf("create other: %v", err)
	}
	replacement := &Claim{
		ID:             claim.ID,
		Version:        1,
		CompanyID:      companyID,
		FacilityID:     facilityID,
		PatientPartyID: claim.PatientPartyID,
		PayerCode:      claim.PayerCode,
		ServiceStart:   claim.ServiceStart,
		ServiceEnd:     claim.ServiceEnd,
		Currency:       claim.Currency,
		ClaimedMinor:   1,
		Status:         StatusDraft,
		Lines: []ClaimLine{
			{ID: other.Lines[0].ID, LineNo: 1, CodeSystem: "INA-CBG", Code: "K-9-9-9", AmountMinor: 1, Currency: "IDR"},
		},
	}
	if err := repository.Update(ctx, pool.Querier(), replacement); !errors.Is(err, ErrWriteConflict) {
		t.Fatalf("colliding line update err = %v, want ErrWriteConflict", err)
	}
}

// TestClaimNegativeAmountMapsToValidationError bypasses service validation so a
// database check violation proves the write boundary rewrites storage codes.
func TestClaimNegativeAmountMapsToValidationError(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("negative-amount")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	claim.ClaimedMinor = -1
	err := repository.Create(ctx, pool.Querier(), claim)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
	var classified *errs.Error
	if !errors.As(err, &classified) || classified.Code != "claims.claim.validation_failed" {
		t.Fatalf("code = %v, want claims.claim.validation_failed", classified)
	}
}

func TestClaimCrossTenantIsolation(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("tenant-a")
	otherCompanyID, otherFacilityID := uniqueScope("tenant-b")
	t.Cleanup(func() {
		deleteClaimsForScope(t, pool, companyID, facilityID)
		deleteClaimsForScope(t, pool, otherCompanyID, otherFacilityID)
	})

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := repository.Get(ctx, pool.Querier(), otherCompanyID, otherFacilityID, claim.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant get err = %v, want ErrNotFound", err)
	}

	candidate := newClaimFixture(otherCompanyID, otherFacilityID)
	candidate.ID = claim.ID
	candidate.Version = 1
	candidate.Lines[0].ID = ids.New().New()
	candidate.Lines[1].ID = ids.New().New()
	if err := repository.Update(ctx, pool.Querier(), candidate); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant update err = %v, want ErrNotFound", err)
	}

	other, err := repository.List(ctx, pool.Querier(), otherCompanyID, otherFacilityID, 10, "", "")
	if err != nil {
		t.Fatalf("cross-tenant list: %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("cross-tenant list = %+v, want empty", other)
	}

	own, err := repository.List(ctx, pool.Querier(), companyID, facilityID, 10, "", "")
	if err != nil {
		t.Fatalf("own list: %v", err)
	}
	if len(own) != 1 || own[0].ID != claim.ID {
		t.Fatalf("own list = %+v", own)
	}
}

func TestClaimListKeysetPagination(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("keyset")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	created := make([]*Claim, 0, 5)
	for index := 0; index < 5; index++ {
		claim := newClaimFixture(companyID, facilityID)
		claim.PayerMemberRef = fmt.Sprintf("member-%d", index)
		if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
			t.Fatalf("create %d: %v", index, err)
		}
		created = append(created, claim)
	}

	seen := make([]Claim, 0, 5)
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
		afterCreatedAt, afterID = claimCursor(&last)
	}
	if len(seen) != 5 {
		t.Fatalf("listed %d claims, want 5", len(seen))
	}
	idsSeen := make(map[string]bool, len(seen))
	for index, claim := range seen {
		if idsSeen[claim.ID] {
			t.Fatalf("claim %s listed twice", claim.ID)
		}
		idsSeen[claim.ID] = true
		if index == 0 {
			continue
		}
		previous := seen[index-1]
		if claim.CreatedAt.After(previous.CreatedAt) {
			t.Fatalf("claim %s created after %s but listed later", claim.ID, previous.ID)
		}
		if claim.CreatedAt.Equal(previous.CreatedAt) && claim.ID >= previous.ID {
			t.Fatalf("ties are not ordered by id descending: %s then %s", previous.ID, claim.ID)
		}
	}
}

func TestClaimConcurrentUpdatesApplyOnce(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("concurrent")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}

	const writers = 8
	candidates := make([]*Claim, writers)
	results := make([]error, writers)
	var group sync.WaitGroup
	for position := 0; position < writers; position++ {
		candidate := newClaimFixture(companyID, facilityID)
		candidate.ID = claim.ID
		candidate.Version = 1
		candidate.PayerMemberRef = fmt.Sprintf("writer-%d", position)
		candidate.ClaimedMinor = 1000
		candidate.Lines = []ClaimLine{
			{ID: ids.New().New(), LineNo: 1, CodeSystem: "INA-CBG", Code: "K-9-9-9", AmountMinor: 1000, Currency: "IDR"},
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

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Version != 2 {
		t.Fatalf("final version = %d, want 2", final.Version)
	}
	if final.PayerMemberRef != candidates[winner].PayerMemberRef {
		t.Fatalf("final payer member ref = %q, want %q", final.PayerMemberRef, candidates[winner].PayerMemberRef)
	}
	if len(final.Lines) != 1 || final.Lines[0].ID != candidates[winner].Lines[0].ID {
		t.Fatalf("final lines = %+v", final.Lines)
	}
}

// markClaimSubmitted moves a claim out of draft without bumping its version, so
// the update status guard can be exercised on a current version.
func markClaimSubmitted(t *testing.T, pool *postgres.Pool, id string) {
	t.Helper()
	if _, err := pool.Querier().Exec(context.Background(),
		"update claims.claim set status = 'submitted', submitted_at = now() where id = $1", id); err != nil {
		t.Fatalf("mark submitted: %v", err)
	}
}

func deleteClaimsForScope(t *testing.T, pool *postgres.Pool, companyID, facilityID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Querier().Exec(ctx, `
		delete from claims.claim_line
		 where claim_id in (select id from claims.claim where company_id = $1 and facility_id = $2)`,
		companyID, facilityID); err != nil {
		t.Logf("cleanup claim lines: %v", err)
	}
	if _, err := pool.Querier().Exec(ctx, "delete from claims.claim where company_id = $1 and facility_id = $2",
		companyID, facilityID); err != nil {
		t.Logf("cleanup claims: %v", err)
	}
}

func deleteClaimByID(t *testing.T, pool *postgres.Pool, id string) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Querier().Exec(ctx, "delete from claims.claim_line where claim_id = $1", id); err != nil {
		t.Logf("cleanup claim lines %s: %v", id, err)
	}
	if _, err := pool.Querier().Exec(ctx, "delete from claims.claim where id = $1", id); err != nil {
		t.Logf("cleanup claim %s: %v", id, err)
	}
}

func claimRowCountByPatient(t *testing.T, pool *postgres.Pool, companyID, facilityID, patientID string) int {
	t.Helper()
	rows, err := pool.Querier().Query(context.Background(), `
		select id from claims.claim
		 where company_id = $1 and facility_id = $2 and patient_party_id = $3`,
		companyID, facilityID, patientID)
	if err != nil {
		t.Fatalf("count claims: %v", err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan claim: %v", err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("count claims: %v", err)
	}
	return count
}
