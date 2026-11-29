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

// diagnosisGuard is the claim identity and version that guards one diagnosis
// replacement.
func diagnosisGuard(claim *Claim, version int64) *Claim {
	return &Claim{
		ID:         claim.ID,
		Version:    version,
		CompanyID:  claim.CompanyID,
		FacilityID: claim.FacilityID,
		Status:     StatusDraft,
	}
}

// newDiagnosisSet builds a replacement list with server identities and one-based
// sequence; the first entry is primary when primary is true.
func newDiagnosisSet(primary bool, codes ...string) []ClaimDiagnosis {
	generator := ids.New()
	diagnoses := make([]ClaimDiagnosis, 0, len(codes))
	for index, code := range codes {
		diagnoses = append(diagnoses, ClaimDiagnosis{
			ID:       generator.New(),
			System:   "ICD-10",
			Code:     code,
			Sequence: index + 1,
			Primary:  primary && index == 0,
		})
	}
	return diagnoses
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

func TestDiagnosisReplaceAndGet(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("diagnoses")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}

	empty, err := repository.GetDiagnoses(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get empty diagnoses: %v", err)
	}
	if empty.ClaimID != claim.ID || empty.Version != 1 || len(empty.Diagnoses) != 0 {
		t.Fatalf("empty set = %+v", empty)
	}

	first := newDiagnosisSet(true, "A09", "E86")
	version, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 1), first)
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if version != 2 {
		t.Fatalf("version = %d, want 2", version)
	}
	for index := range first {
		if first[index].Version != 1 || first[index].CreatedAt.IsZero() || first[index].ClaimID != claim.ID {
			t.Fatalf("stored diagnosis %d = %+v", index, first[index])
		}
	}

	loaded, err := repository.GetDiagnoses(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get diagnoses: %v", err)
	}
	if loaded.ClaimID != claim.ID || loaded.Version != 2 || len(loaded.Diagnoses) != 2 {
		t.Fatalf("loaded set = %+v", loaded)
	}
	for index, want := range first {
		if loaded.Diagnoses[index].ID != want.ID {
			t.Fatalf("diagnosis %d id = %q, want %q", index, loaded.Diagnoses[index].ID, want.ID)
		}
	}
	if got := loaded.Diagnoses[0]; got.Sequence != 1 || got.System != "ICD-10" || got.Code != "A09" || !got.Primary {
		t.Fatalf("first diagnosis = %+v", got)
	}
	if got := loaded.Diagnoses[1]; got.Sequence != 2 || got.Code != "E86" || got.Primary {
		t.Fatalf("second diagnosis = %+v", got)
	}

	aggregate, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get claim: %v", err)
	}
	if aggregate.Version != 2 {
		t.Fatalf("claim version = %d, want 2", aggregate.Version)
	}
	if len(aggregate.Diagnoses) != 0 {
		t.Fatalf("claim aggregate carries diagnoses: %+v", aggregate.Diagnoses)
	}

	second := newDiagnosisSet(true, "Z00")
	version, err = repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 2), second)
	if err != nil {
		t.Fatalf("second replace: %v", err)
	}
	if version != 3 {
		t.Fatalf("second version = %d, want 3", version)
	}
	replaced, err := repository.GetDiagnoses(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get replaced diagnoses: %v", err)
	}
	if replaced.Version != 3 || len(replaced.Diagnoses) != 1 || replaced.Diagnoses[0].Code != "Z00" {
		t.Fatalf("replaced set = %+v", replaced)
	}
	for _, diagnosis := range replaced.Diagnoses {
		if diagnosis.ID == first[0].ID || diagnosis.ID == first[1].ID {
			t.Fatalf("replacement kept an old diagnosis row: %+v", diagnosis)
		}
	}
}

func TestDiagnosisReplaceRejectsStaleVersion(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("diagnosis-stale")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	first := newDiagnosisSet(true, "A09", "E86")
	if _, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 1), first); err != nil {
		t.Fatalf("first replace: %v", err)
	}

	stale := newDiagnosisSet(true, "Z00")
	if _, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 1), stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale replace err = %v, want ErrVersionConflict", err)
	}

	loaded, err := repository.GetDiagnoses(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get diagnoses: %v", err)
	}
	if loaded.Version != 2 || len(loaded.Diagnoses) != 2 || loaded.Diagnoses[0].Code != "A09" {
		t.Fatalf("stale replace changed the set: %+v", loaded)
	}
}

func TestDiagnosisReplaceRejectsNonDraft(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("diagnosis-status")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	markClaimSubmitted(t, pool, claim.ID)

	if _, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 1), newDiagnosisSet(true, "A09")); !errors.Is(err, ErrStatusConflict) {
		t.Fatalf("non-draft replace err = %v, want ErrStatusConflict", err)
	}
	loaded, err := repository.GetDiagnoses(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get diagnoses: %v", err)
	}
	if loaded.Version != 1 || len(loaded.Diagnoses) != 0 {
		t.Fatalf("non-draft replace changed the set: %+v", loaded)
	}
}

func TestDiagnosisConcurrentReplaceAppliesOnce(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("diagnosis-concurrent")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}

	const writers = 8
	candidates := make([][]ClaimDiagnosis, writers)
	results := make([]error, writers)
	var group sync.WaitGroup
	for position := 0; position < writers; position++ {
		candidate := newDiagnosisSet(true, fmt.Sprintf("Z%02d", position))
		candidates[position] = candidate
		group.Add(1)
		go func(position int) {
			defer group.Done()
			_, results[position] = repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 1), candidates[position])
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

	final, err := repository.GetDiagnoses(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get diagnoses: %v", err)
	}
	if final.Version != 2 {
		t.Fatalf("final version = %d, want 2", final.Version)
	}
	if len(final.Diagnoses) != 1 || final.Diagnoses[0].Code != candidates[winner][0].Code {
		t.Fatalf("final diagnoses = %+v, want writer %d's code %q", final.Diagnoses, winner, candidates[winner][0].Code)
	}
}

func TestDiagnosisCrossTenantIsolation(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("diagnosis-tenant-a")
	otherCompanyID, otherFacilityID := uniqueScope("diagnosis-tenant-b")
	t.Cleanup(func() {
		deleteClaimsForScope(t, pool, companyID, facilityID)
		deleteClaimsForScope(t, pool, otherCompanyID, otherFacilityID)
	})

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 1), newDiagnosisSet(true, "A09")); err != nil {
		t.Fatalf("replace: %v", err)
	}

	if _, err := repository.GetDiagnoses(ctx, pool.Querier(), otherCompanyID, otherFacilityID, claim.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant get err = %v, want ErrNotFound", err)
	}
	foreign := &Claim{
		ID:         claim.ID,
		Version:    2,
		CompanyID:  otherCompanyID,
		FacilityID: otherFacilityID,
		Status:     StatusDraft,
	}
	if _, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), foreign, newDiagnosisSet(true, "Z00")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant replace err = %v, want ErrNotFound", err)
	}
	own, err := repository.GetDiagnoses(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("own get: %v", err)
	}
	if own.Version != 2 || len(own.Diagnoses) != 1 || own.Diagnoses[0].Code != "A09" {
		t.Fatalf("cross-tenant replace changed the set: %+v", own)
	}
}

// TestDiagnosisWriteConstraintsMapToDeclaredErrors proves the diagnosis unique
// constraints are reported as the declared claim write conflict, never as
// storage.*.
func TestDiagnosisWriteConstraintsMapToDeclaredErrors(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()

	t.Run("duplicate system and code", func(t *testing.T) {
		companyID, facilityID := uniqueScope("diagnosis-duplicate")
		t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })
		claim := newClaimFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
			t.Fatalf("create: %v", err)
		}
		duplicates := []ClaimDiagnosis{
			{ID: ids.New().New(), System: "ICD-10", Code: "A09", Sequence: 1, Primary: true},
			{ID: ids.New().New(), System: "ICD-10", Code: "A09", Sequence: 2},
		}
		_, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 1), duplicates)
		if !errors.Is(err, ErrWriteConflict) {
			t.Fatalf("duplicate err = %v, want ErrWriteConflict", err)
		}
		var classified *errs.Error
		if !errors.As(err, &classified) || classified.Code != "claims.claim.write_conflict" {
			t.Fatalf("duplicate code = %v, want claims.claim.write_conflict", classified)
		}
	})

	t.Run("two primary diagnoses", func(t *testing.T) {
		companyID, facilityID := uniqueScope("diagnosis-primary")
		t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })
		claim := newClaimFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
			t.Fatalf("create: %v", err)
		}
		diagnoses := []ClaimDiagnosis{
			{ID: ids.New().New(), System: "ICD-10", Code: "A09", Sequence: 1, Primary: true},
			{ID: ids.New().New(), System: "ICD-10", Code: "E86", Sequence: 2, Primary: true},
		}
		_, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 1), diagnoses)
		if !errors.Is(err, ErrWriteConflict) {
			t.Fatalf("two primaries err = %v, want ErrWriteConflict", err)
		}
	})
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

// claimGuard is the claim identity and version that guards one lifecycle
// transition.
func claimGuard(claim *Claim, version int64) *Claim {
	return &Claim{
		ID:         claim.ID,
		Version:    version,
		CompanyID:  claim.CompanyID,
		FacilityID: claim.FacilityID,
	}
}

// TestClaimSubmitTransition drives draft -> submitted: the guarded update bumps
// the version, stamps the supplied instant, records the payer reference, and
// refuses a stale version or a wrong status at the current version.
func TestClaimSubmitTransition(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("submit")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	submittedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	version, err := repository.Submit(ctx, pool.Querier(), claimGuard(claim, 1), " BPJS-REF-1 ", submittedAt)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if version != 2 {
		t.Fatalf("version = %d, want 2", version)
	}
	loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if loaded.Version != 2 || loaded.Status != StatusSubmitted {
		t.Fatalf("submitted claim = %+v", loaded)
	}
	if loaded.SubmittedAt == nil || !loaded.SubmittedAt.Equal(submittedAt) {
		t.Fatalf("submitted_at = %v, want %v", loaded.SubmittedAt, submittedAt)
	}
	if loaded.DecidedAt != nil || loaded.ApprovedMinor != nil {
		t.Fatalf("submitted decision fields = %v/%v", loaded.DecidedAt, loaded.ApprovedMinor)
	}
	if loaded.PayerClaimRef != " BPJS-REF-1 " {
		t.Fatalf("payer claim ref = %q, want the stored value the caller supplied", loaded.PayerClaimRef)
	}

	if _, err := repository.Submit(ctx, pool.Querier(), claimGuard(claim, 1), "BPJS-REF-2", submittedAt); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale submit err = %v, want ErrVersionConflict", err)
	}
	if _, err := repository.Submit(ctx, pool.Querier(), claimGuard(claim, 2), "BPJS-REF-2", submittedAt); !errors.Is(err, ErrStatusConflict) {
		t.Fatalf("current non-draft submit err = %v, want ErrStatusConflict", err)
	}
}

// TestClaimDecisionTransition drives submitted -> accepted and submitted ->
// rejected: the guarded update stamps the decision instant, sets the approved
// amount only for accepted, and refuses a stale version or a wrong status.
func TestClaimDecisionTransition(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("decision")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	submittedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	decidedAt := submittedAt.Add(48 * time.Hour)
	newSubmittedClaim := func() *Claim {
		t.Helper()
		claim := newClaimFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
			t.Fatalf("create: %v", err)
		}
		if _, err := repository.Submit(ctx, pool.Querier(), claimGuard(claim, 1), "", submittedAt); err != nil {
			t.Fatalf("submit: %v", err)
		}
		return claim
	}

	t.Run("accepted", func(t *testing.T) {
		claim := newSubmittedClaim()
		approved := int64(1200000)
		version, err := repository.Decide(ctx, pool.Querier(), claimGuard(claim, 2), StatusAccepted, &approved, "BPJS-DECIDED", decidedAt)
		if err != nil {
			t.Fatalf("decide: %v", err)
		}
		if version != 3 {
			t.Fatalf("version = %d, want 3", version)
		}
		loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if loaded.Status != StatusAccepted || loaded.ApprovedMinor == nil || *loaded.ApprovedMinor != approved {
			t.Fatalf("accepted claim = %+v", loaded)
		}
		if loaded.DecidedAt == nil || !loaded.DecidedAt.Equal(decidedAt) {
			t.Fatalf("decided_at = %v, want %v", loaded.DecidedAt, decidedAt)
		}
		if loaded.SubmittedAt == nil || !loaded.SubmittedAt.Equal(submittedAt) {
			t.Fatalf("submitted_at = %v, want %v", loaded.SubmittedAt, submittedAt)
		}
		if loaded.PayerClaimRef != "BPJS-DECIDED" {
			t.Fatalf("payer claim ref = %q, want BPJS-DECIDED", loaded.PayerClaimRef)
		}

		if _, err := repository.Decide(ctx, pool.Querier(), claimGuard(claim, 2), StatusRejected, nil, "", decidedAt); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("stale decide err = %v, want ErrVersionConflict", err)
		}
		if _, err := repository.Decide(ctx, pool.Querier(), claimGuard(claim, 3), StatusRejected, nil, "", decidedAt); !errors.Is(err, ErrStatusConflict) {
			t.Fatalf("terminal decide err = %v, want ErrStatusConflict", err)
		}
	})

	t.Run("rejected", func(t *testing.T) {
		claim := newSubmittedClaim()
		version, err := repository.Decide(ctx, pool.Querier(), claimGuard(claim, 2), StatusRejected, nil, "", decidedAt)
		if err != nil {
			t.Fatalf("decide: %v", err)
		}
		if version != 3 {
			t.Fatalf("version = %d, want 3", version)
		}
		loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if loaded.Status != StatusRejected || loaded.ApprovedMinor != nil {
			t.Fatalf("rejected claim = %+v", loaded)
		}
		if loaded.DecidedAt == nil || !loaded.DecidedAt.Equal(decidedAt) {
			t.Fatalf("decided_at = %v, want %v", loaded.DecidedAt, decidedAt)
		}
	})

	t.Run("keeps the submitted payer reference", func(t *testing.T) {
		claim := newClaimFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
			t.Fatalf("create: %v", err)
		}
		if _, err := repository.Submit(ctx, pool.Querier(), claimGuard(claim, 1), "BPJS-SUBMIT-REF", submittedAt); err != nil {
			t.Fatalf("submit: %v", err)
		}
		approved := int64(1000)
		if _, err := repository.Decide(ctx, pool.Querier(), claimGuard(claim, 2), StatusAccepted, &approved, "", decidedAt); err != nil {
			t.Fatalf("decide: %v", err)
		}
		loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if loaded.PayerClaimRef != "BPJS-SUBMIT-REF" {
			t.Fatalf("payer claim ref = %q, want BPJS-SUBMIT-REF", loaded.PayerClaimRef)
		}
	})
}

// TestClaimDecisionRejectsInvalidApprovedAmount lets the database check decide
// the approved bounds, so a caller that bypasses the service cannot store an
// approved amount above the claimed total or an amount on a rejected claim.
func TestClaimDecisionRejectsInvalidApprovedAmount(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("decision-bounds")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	submittedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	decidedAt := submittedAt.Add(time.Hour)
	newSubmittedClaim := func() *Claim {
		t.Helper()
		claim := newClaimFixture(companyID, facilityID)
		if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
			t.Fatalf("create: %v", err)
		}
		if _, err := repository.Submit(ctx, pool.Querier(), claimGuard(claim, 1), "", submittedAt); err != nil {
			t.Fatalf("submit: %v", err)
		}
		return claim
	}

	t.Run("accepted above claimed", func(t *testing.T) {
		claim := newSubmittedClaim()
		approved := claim.ClaimedMinor + 1
		if _, err := repository.Decide(ctx, pool.Querier(), claimGuard(claim, 2), StatusAccepted, &approved, "", decidedAt); !errors.Is(err, ErrValidation) {
			t.Fatalf("err = %v, want ErrValidation", err)
		}
	})
	t.Run("accepted without approved", func(t *testing.T) {
		claim := newSubmittedClaim()
		if _, err := repository.Decide(ctx, pool.Querier(), claimGuard(claim, 2), StatusAccepted, nil, "", decidedAt); !errors.Is(err, ErrValidation) {
			t.Fatalf("err = %v, want ErrValidation", err)
		}
	})
	t.Run("rejected with approved", func(t *testing.T) {
		claim := newSubmittedClaim()
		approved := int64(1)
		if _, err := repository.Decide(ctx, pool.Querier(), claimGuard(claim, 2), StatusRejected, &approved, "", decidedAt); !errors.Is(err, ErrValidation) {
			t.Fatalf("err = %v, want ErrValidation", err)
		}
	})
}

// TestClaimVoidTransition drives draft -> void: the guarded update bumps the
// version and writes no submission or decision timestamp.
func TestClaimVoidTransition(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("void")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	version, err := repository.Void(ctx, pool.Querier(), claimGuard(claim, 1))
	if err != nil {
		t.Fatalf("void: %v", err)
	}
	if version != 2 {
		t.Fatalf("version = %d, want 2", version)
	}
	loaded, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if loaded.Status != StatusVoid || loaded.SubmittedAt != nil || loaded.DecidedAt != nil || loaded.ApprovedMinor != nil {
		t.Fatalf("void claim = %+v", loaded)
	}
	if _, err := repository.Void(ctx, pool.Querier(), claimGuard(claim, 1)); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale void err = %v, want ErrVersionConflict", err)
	}
	if _, err := repository.Void(ctx, pool.Querier(), claimGuard(claim, 2)); !errors.Is(err, ErrStatusConflict) {
		t.Fatalf("current terminal void err = %v, want ErrStatusConflict", err)
	}
}

// TestClaimTransitionCrossTenantIsolation proves a transition guarded with
// another tenant's scope matches no row and reports the claim as absent.
func TestClaimTransitionCrossTenantIsolation(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("transition-tenant-a")
	otherCompanyID, otherFacilityID := uniqueScope("transition-tenant-b")
	t.Cleanup(func() {
		deleteClaimsForScope(t, pool, companyID, facilityID)
		deleteClaimsForScope(t, pool, otherCompanyID, otherFacilityID)
	})

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	foreign := &Claim{ID: claim.ID, Version: 1, CompanyID: otherCompanyID, FacilityID: otherFacilityID}
	submittedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if _, err := repository.Submit(ctx, pool.Querier(), foreign, "", submittedAt); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant submit err = %v, want ErrNotFound", err)
	}
	if _, err := repository.Void(ctx, pool.Querier(), foreign); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant void err = %v, want ErrNotFound", err)
	}
	if _, err := repository.Decide(ctx, pool.Querier(), foreign, StatusRejected, nil, "", submittedAt); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant decide err = %v, want ErrNotFound", err)
	}
	own, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("own get: %v", err)
	}
	if own.Version != 1 || own.Status != StatusDraft {
		t.Fatalf("cross-tenant transitions changed the claim: %+v", own)
	}
}

// TestClaimPayerReferenceConflict submits and decides claims whose payer
// reference collides with an existing claim for the same company and payer. The
// unique index is the only unique constraint a transition can hit, so the
// repository reports the declared payer-reference conflict, never storage.*.
func TestClaimPayerReferenceConflict(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("payer-ref")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	submittedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	decidedAt := submittedAt.Add(time.Hour)
	first := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), first); err != nil {
		t.Fatalf("create first: %v", err)
	}
	if _, err := repository.Submit(ctx, pool.Querier(), claimGuard(first, 1), "BPJS-COLLISION", submittedAt); err != nil {
		t.Fatalf("submit first: %v", err)
	}

	second := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), second); err != nil {
		t.Fatalf("create second: %v", err)
	}
	_, err := repository.Submit(ctx, pool.Querier(), claimGuard(second, 1), "BPJS-COLLISION", submittedAt)
	if !errors.Is(err, ErrPayerReferenceConflict) {
		t.Fatalf("colliding submit err = %v, want ErrPayerReferenceConflict", err)
	}
	var classified *errs.Error
	if !errors.As(err, &classified) || classified.Code != "claims.claim.payer_reference_conflict" {
		t.Fatalf("colliding submit code = %v, want claims.claim.payer_reference_conflict", classified)
	}
	unchanged, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, second.ID)
	if err != nil {
		t.Fatalf("get second: %v", err)
	}
	if unchanged.Status != StatusDraft || unchanged.Version != 1 {
		t.Fatalf("colliding submit changed the claim: %+v", unchanged)
	}

	third := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), third); err != nil {
		t.Fatalf("create third: %v", err)
	}
	if _, err := repository.Submit(ctx, pool.Querier(), claimGuard(third, 1), "", submittedAt); err != nil {
		t.Fatalf("submit third: %v", err)
	}
	approved := int64(1000)
	_, err = repository.Decide(ctx, pool.Querier(), claimGuard(third, 2), StatusAccepted, &approved, "BPJS-COLLISION", decidedAt)
	if !errors.Is(err, ErrPayerReferenceConflict) {
		t.Fatalf("colliding decide err = %v, want ErrPayerReferenceConflict", err)
	}
}

// TestClaimConcurrentDecisionsApplyOnce runs eight decisions against one
// submitted claim at the same current version: exactly one wins, the rest are
// stale preconditions, and the claim ends accepted at one version.
func TestClaimConcurrentDecisionsApplyOnce(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("decision-concurrent")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	submittedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	decidedAt := submittedAt.Add(time.Hour)
	if _, err := repository.Submit(ctx, pool.Querier(), claimGuard(claim, 1), "", submittedAt); err != nil {
		t.Fatalf("submit: %v", err)
	}

	const writers = 8
	approved := claim.ClaimedMinor
	results := make([]error, writers)
	var group sync.WaitGroup
	for position := 0; position < writers; position++ {
		group.Add(1)
		go func(position int) {
			defer group.Done()
			_, results[position] = repository.Decide(ctx, pool.Querier(), claimGuard(claim, 2),
				StatusAccepted, &approved, fmt.Sprintf("BPJS-CONCURRENT-%d", position), decidedAt)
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
		t.Fatalf("successful decisions = %d, want 1", succeeded)
	}
	if conflicted != writers-1 {
		t.Fatalf("stale decisions = %d, want %d", conflicted, writers-1)
	}

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Status != StatusAccepted || final.Version != 3 || final.ApprovedMinor == nil || *final.ApprovedMinor != approved {
		t.Fatalf("final claim = %+v", final)
	}
}

// TestClaimConcurrentVoidsApplyOnce runs eight voids against one draft claim at
// the same current version: exactly one wins, the rest are stale preconditions,
// and the claim ends void at one version.
func TestClaimConcurrentVoidsApplyOnce(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("void-concurrent")
	t.Cleanup(func() { deleteClaimsForScope(t, pool, companyID, facilityID) })

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}

	const writers = 8
	results := make([]error, writers)
	var group sync.WaitGroup
	for position := 0; position < writers; position++ {
		group.Add(1)
		go func(position int) {
			defer group.Done()
			_, results[position] = repository.Void(ctx, pool.Querier(), claimGuard(claim, 1))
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

	final, err := repository.Get(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if final.Status != StatusVoid || final.Version != 2 {
		t.Fatalf("final claim = %+v", final)
	}
}

// TestHasPrimaryDiagnosis proves the submit prerequisite read sees the primary
// flag alone, not just the presence of a diagnosis row, and that another
// tenant's diagnosis rows cannot satisfy it.
func TestHasPrimaryDiagnosis(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, facilityID := uniqueScope("primary")
	otherCompanyID, otherFacilityID := uniqueScope("primary-other")
	t.Cleanup(func() {
		deleteClaimsForScope(t, pool, companyID, facilityID)
		deleteClaimsForScope(t, pool, otherCompanyID, otherFacilityID)
	})

	claim := newClaimFixture(companyID, facilityID)
	if err := repository.Create(ctx, pool.Querier(), claim); err != nil {
		t.Fatalf("create: %v", err)
	}
	has, err := repository.HasPrimaryDiagnosis(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("has primary: %v", err)
	}
	if has {
		t.Fatal("a claim without diagnoses reports a primary diagnosis")
	}

	if _, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 1), newDiagnosisSet(true, "A09")); err != nil {
		t.Fatalf("replace with primary: %v", err)
	}
	has, err = repository.HasPrimaryDiagnosis(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("has primary: %v", err)
	}
	if !has {
		t.Fatal("a claim with a primary diagnosis reports none")
	}
	has, err = repository.HasPrimaryDiagnosis(ctx, pool.Querier(), otherCompanyID, otherFacilityID, claim.ID)
	if err != nil {
		t.Fatalf("cross-tenant has primary: %v", err)
	}
	if has {
		t.Fatal("another tenant's diagnosis row satisfied the primary check")
	}

	if _, err := repository.ReplaceDiagnoses(ctx, pool.Querier(), diagnosisGuard(claim, 2), newDiagnosisSet(false, "A09", "E86")); err != nil {
		t.Fatalf("replace without primary: %v", err)
	}
	has, err = repository.HasPrimaryDiagnosis(ctx, pool.Querier(), companyID, facilityID, claim.ID)
	if err != nil {
		t.Fatalf("has primary: %v", err)
	}
	if has {
		t.Fatal("a claim whose diagnoses are all secondary reports a primary diagnosis")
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
		delete from claims.claim_diagnosis
		 where claim_id in (select id from claims.claim where company_id = $1 and facility_id = $2)`,
		companyID, facilityID); err != nil {
		t.Logf("cleanup claim diagnoses: %v", err)
	}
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
	if _, err := pool.Querier().Exec(ctx, "delete from claims.claim_diagnosis where claim_id = $1", id); err != nil {
		t.Logf("cleanup claim diagnoses %s: %v", id, err)
	}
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
