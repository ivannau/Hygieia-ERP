//go:build integration

package idempotency

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

var errClaimNotGranted error = errors.New("idempotency claim was not granted")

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

func integrationScope(subject string) Scope {
	return Scope{
		Company:  "integration-company",
		Facility: "integration-facility",
		Issuer:   "urn:hygieia:test",
		Subject:  subject,
		Method:   "POST",
		Path:     "/api/v1/org/companies",
	}
}

func integrationRecord(scope Scope, key string) Record {
	fingerprint := sha256.Sum256([]byte(`{"code":"IT","name":"Rumah Sakit"}`))
	return Record{
		ID:          ids.New().New(),
		Class:       contracts.IdempotencyBusiness,
		Scope:       scope,
		Key:         key,
		Fingerprint: fingerprint[:],
		KeyID:       "integration-key",
		HorizonDays: 30,
	}
}

func integrationResponse(id string) StoredResponse {
	return StoredResponse{
		Status:      201,
		Location:    "/api/v1/org/companies/" + id,
		ETag:        `"v1"`,
		ContentType: "application/json",
		Body:        []byte(`{"id":"` + id + `"}`),
	}
}

func claimAndComplete(t *testing.T, tx *postgres.TxManager, repo *Repository, record Record, response StoredResponse) {
	t.Helper()
	err := tx.Run(context.Background(), postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		claimed, claimErr := repo.Claim(ctx, q, record)
		if claimErr != nil {
			return claimErr
		}
		if !claimed {
			return errClaimNotGranted
		}
		return repo.Complete(ctx, q, record.ID, response, record.HorizonDays)
	})
	if err != nil {
		t.Fatalf("claim and complete %s: %v", record.Key, err)
	}
}

func deleteRecords(t *testing.T, pool *postgres.Pool, records []Record) {
	t.Helper()
	for _, record := range records {
		if _, err := pool.Querier().Exec(context.Background(), "delete from platform.idempotency where id = $1", record.ID); err != nil {
			t.Logf("cleanup idempotency %s: %v", record.ID, err)
		}
	}
}

func backdateRecord(t *testing.T, pool *postgres.Pool, id, responseOffset, expiryOffset string) {
	t.Helper()
	query := `update platform.idempotency
	             set response_expires_at = now() + $2::interval,
	                 expires_at = now() + $3::interval
	           where id = $1`
	if _, err := pool.Querier().Exec(context.Background(), query, id, responseOffset, expiryOffset); err != nil {
		t.Fatalf("backdate idempotency %s: %v", id, err)
	}
}

func TestFindReportsExpiredResponseAsNotReplayable(t *testing.T) {
	pool := testPool(t)
	repo := NewRepository()
	scope := integrationScope("expiry")
	key := "it-expiry-" + ids.New().New()
	record := integrationRecord(scope, key)
	claimAndComplete(t, postgres.NewTxManager(pool), repo, record, integrationResponse("company-expiry"))
	t.Cleanup(func() { deleteRecords(t, pool, []Record{record}) })

	found, err := repo.Find(context.Background(), pool.Querier(), scope, key)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if found == nil || !found.Replayable {
		t.Fatalf("fresh record is not replayable: %+v", found)
	}

	backdateRecord(t, pool, record.ID, "-1 hour", "1 day")
	found, err = repo.Find(context.Background(), pool.Querier(), scope, key)
	if err != nil {
		t.Fatalf("find expired: %v", err)
	}
	if found == nil {
		t.Fatal("expired record disappeared before the sweep")
	}
	if found.Replayable {
		t.Fatal("an expired response is still marked replayable")
	}
	if len(found.Response.Body) == 0 {
		t.Fatal("the retention sweep, not the read, must clear the body")
	}
}

func TestSweepTombstonesThenPurges(t *testing.T) {
	pool := testPool(t)
	tx := postgres.NewTxManager(pool)
	repo := NewRepository()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sweeper := NewSweeper(tx, repo, clock.System{}, logger)
	scope := integrationScope("sweep")

	tombstoneRecord := integrationRecord(scope, "it-sweep-tombstone-"+ids.New().New())
	purgeRecord := integrationRecord(scope, "it-sweep-purge-"+ids.New().New())
	intactRecord := integrationRecord(scope, "it-sweep-intact-"+ids.New().New())
	claimAndComplete(t, tx, repo, tombstoneRecord, integrationResponse("company-tombstone"))
	claimAndComplete(t, tx, repo, purgeRecord, integrationResponse("company-purge"))
	claimAndComplete(t, tx, repo, intactRecord, integrationResponse("company-intact"))
	t.Cleanup(func() { deleteRecords(t, pool, []Record{tombstoneRecord, purgeRecord, intactRecord}) })

	backdateRecord(t, pool, tombstoneRecord.ID, "-1 hour", "1 day")
	backdateRecord(t, pool, purgeRecord.ID, "-1 hour", "-1 minute")

	tombstoned, purged, err := sweeper.SweepOnce(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if tombstoned < 2 {
		t.Fatalf("tombstoned = %d, want at least 2", tombstoned)
	}
	if purged < 1 {
		t.Fatalf("purged = %d, want at least 1", purged)
	}

	var bodyCleared, contentCleared, isTombstoned bool
	var version int64
	query := `select response_body is null, response_content_type = '', tombstoned_at is not null, version
	            from platform.idempotency
	           where id = $1`
	if err := pool.Querier().QueryRow(context.Background(), query, tombstoneRecord.ID).
		Scan(&bodyCleared, &contentCleared, &isTombstoned, &version); err != nil {
		t.Fatalf("read tombstone: %v", err)
	}
	if !bodyCleared {
		t.Fatal("tombstoned response still carries a body")
	}
	if !contentCleared {
		t.Fatal("tombstoned response still carries a content type")
	}
	if !isTombstoned {
		t.Fatal("tombstoned_at was not set")
	}
	if version < 2 {
		t.Fatalf("version = %d, want at least 2", version)
	}

	var purgedID string
	err = pool.Querier().QueryRow(context.Background(),
		"select id from platform.idempotency where id = $1", purgeRecord.ID).Scan(&purgedID)
	if !postgres.IsNoRows(err) {
		if err == nil {
			t.Fatal("purged record still exists")
		}
		t.Fatalf("read purged record: %v", err)
	}

	var intactBody, intactContent, intactTombstoned bool
	var intactVersion int64
	intactQuery := `select response_body is not null, response_content_type <> '', tombstoned_at is null, version
	                  from platform.idempotency
	                 where id = $1`
	if err := pool.Querier().QueryRow(context.Background(), intactQuery, intactRecord.ID).
		Scan(&intactBody, &intactContent, &intactTombstoned, &intactVersion); err != nil {
		t.Fatalf("read intact record: %v", err)
	}
	if !intactBody || !intactContent {
		t.Fatal("the sweep cleared a response that had not expired")
	}
	if !intactTombstoned {
		t.Fatal("the sweep tombstoned a response that had not expired")
	}
	if intactVersion < 2 {
		t.Fatalf("intact version = %d, want at least 2", intactVersion)
	}
}
