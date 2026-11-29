package idempotency

import (
	"context"

	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const (
	claimLock   = `set local lock_timeout = '1s'`
	claimUnlock = `set local lock_timeout to default`
	claimSQL    = `
		insert into platform.idempotency (
			id, idempotency_class, scope_digest, idempotency_key,
			company_id, facility_id, fingerprint, fingerprint_key_id,
			response_expires_at, expires_at)
		values ($1, $2, $3, $4, $5, $6, $7, $8, now(), now())
		on conflict (scope_digest, idempotency_key) do nothing`
	findSQL = `
		select fingerprint, fingerprint_key_id,
		       (completed_at is not null and tombstoned_at is null and response_expires_at > now()),
		       coalesce(response_status, 0)::int,
		       coalesce(response_location, ''),
		       coalesce(response_etag, ''),
		       response_content_type,
		       response_body
		  from platform.idempotency
		 where scope_digest = $1 and idempotency_key = $2`
	completeSQL = `
		update platform.idempotency
		   set response_status = $2,
		       response_location = nullif($3, ''),
		       response_etag = nullif($4, ''),
		       response_content_type = $5,
		       response_body = $6,
		       completed_at = now(),
		       response_expires_at = now() + interval '24 hours',
		       expires_at = now() + make_interval(days => $7),
		       version = version + 1
		 where id = $1 and version = 1 and completed_at is null`
)

// Store is the persistence port consumed by the HTTP shell.
type Store interface {
	Claim(ctx context.Context, q postgres.Querier, record Record) (bool, error)
	Find(ctx context.Context, q postgres.Querier, scope Scope, key string) (*Found, error)
	Complete(ctx context.Context, q postgres.Querier, id string, response StoredResponse, horizonDays int) error
}

// Repository implements Store on platform.idempotency.
type Repository struct{}

// NewRepository returns the store.
func NewRepository() *Repository { return &Repository{} }

// Claim inserts the record unless the scope and key already exist. Only the
// claim statement is guarded by the short lock timeout; the deployment's
// setting is restored before the command runs.
func (r *Repository) Claim(ctx context.Context, q postgres.Querier, record Record) (bool, error) {
	if _, err := q.Exec(ctx, claimLock); err != nil {
		return false, err
	}
	tag, err := q.Exec(ctx, claimSQL,
		record.ID, string(record.Class), Digest(record.Scope), record.Key,
		record.Scope.Company, record.Scope.Facility, record.Fingerprint, record.KeyID)
	if err != nil {
		if postgres.IsLockTimeout(err) {
			return false, ErrClaimBusy
		}
		return false, postgres.MapError(err)
	}
	if _, err := q.Exec(ctx, claimUnlock); err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// Find reads a conflicting record.
func (r *Repository) Find(ctx context.Context, q postgres.Querier, scope Scope, key string) (*Found, error) {
	found := &Found{}
	err := q.QueryRow(ctx, findSQL, Digest(scope), key).Scan(
		&found.Fingerprint, &found.KeyID, &found.Replayable,
		&found.Response.Status, &found.Response.Location, &found.Response.ETag,
		&found.Response.ContentType, &found.Response.Body)
	if postgres.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, postgres.MapError(err)
	}
	return found, nil
}

// Complete stores the response on the row this transaction claimed. A row that
// no longer matches the claim is a consistency failure, not a success.
func (r *Repository) Complete(ctx context.Context, q postgres.Querier, id string, response StoredResponse, horizonDays int) error {
	tag, err := q.Exec(ctx, completeSQL, id, response.Status, response.Location,
		response.ETag, response.ContentType, response.Body, horizonDays)
	if err != nil {
		return postgres.MapError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRecordInconsistent
	}
	return nil
}

const tombstoneSQL = `
	update platform.idempotency
	   set tombstoned_at = now(),
	       response_body = null,
	       response_content_type = '',
	       version = version + 1
	 where id in (
	       select id
	         from platform.idempotency
	        where completed_at is not null
	          and tombstoned_at is null
	          and response_expires_at <= now()
	        limit $1
	          for update skip locked)`

const purgeSQL = `
	delete from platform.idempotency
	 where id in (
	       select id
	         from platform.idempotency
	        where expires_at <= now()
	        limit $1
	          for update skip locked)`

// TombstoneBatch redacts up to limit expired responses. The state CAS
// (tombstoned_at is null) is the guard; a version constant is not.
func (r *Repository) TombstoneBatch(ctx context.Context, q postgres.Querier, limit int) (int64, error) {
	tag, err := q.Exec(ctx, tombstoneSQL, limit)
	if err != nil {
		return 0, postgres.MapError(err)
	}
	return tag.RowsAffected(), nil
}

// PurgeBatch deletes up to limit rows whose tombstone horizon has passed.
func (r *Repository) PurgeBatch(ctx context.Context, q postgres.Querier, limit int) (int64, error) {
	tag, err := q.Exec(ctx, purgeSQL, limit)
	if err != nil {
		return 0, postgres.MapError(err)
	}
	return tag.RowsAffected(), nil
}
