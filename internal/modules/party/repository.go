package party

import (
	"context"

	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const partyColumns = `id, company_id, facility_id, kind, display_name, coalesce(external_ref, ''), version, created_at, updated_at`

// Repository reads and writes the party schema. It never opens a transaction.
type Repository struct{}

// NewRepository returns a repository.
func NewRepository() *Repository { return &Repository{} }

// Create inserts a party and fills its server-side fields.
func (r *Repository) Create(ctx context.Context, q postgres.Querier, value *Party) error {
	err := q.QueryRow(ctx, `
		insert into party.party (id, company_id, facility_id, kind, display_name, external_ref)
		values ($1, $2, $3, $4, $5, nullif($6, ''))
		returning version, created_at, updated_at`,
		value.ID, value.CompanyID, value.FacilityID, string(value.Kind), value.DisplayName, value.ExternalRef,
	).Scan(&value.Version, &value.CreatedAt, &value.UpdatedAt)
	return postgres.MapError(err)
}

// Get loads one party inside a tenant scope.
func (r *Repository) Get(ctx context.Context, q postgres.Querier, companyID, facilityID, id string) (*Party, error) {
	value := &Party{}
	err := q.QueryRow(ctx, `
		select `+partyColumns+`
		  from party.party
		 where id = $1 and company_id = $2 and facility_id = $3`, id, companyID, facilityID,
	).Scan(&value.ID, &value.CompanyID, &value.FacilityID, &value.Kind, &value.DisplayName,
		&value.ExternalRef, &value.Version, &value.CreatedAt, &value.UpdatedAt)
	if postgres.IsNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, postgres.MapError(err)
	}
	return value, nil
}

// List returns at most limit parties of one tenant scope ordered by display
// name, starting after the cursor position. The caller reads one extra row to
// detect a further page.
func (r *Repository) List(ctx context.Context, q postgres.Querier, companyID, facilityID string, limit int, afterName, afterID string) ([]Party, error) {
	rows, err := q.Query(ctx, `
		select `+partyColumns+`
		  from party.party
		 where company_id = $1 and facility_id = $2
		   and (display_name, id) > ($3, $4)
		 order by display_name, id
		 limit $5`, companyID, facilityID, afterName, afterID, limit)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	values := make([]Party, 0, 16)
	for rows.Next() {
		var value Party
		if err := rows.Scan(&value.ID, &value.CompanyID, &value.FacilityID, &value.Kind, &value.DisplayName,
			&value.ExternalRef, &value.Version, &value.CreatedAt, &value.UpdatedAt); err != nil {
			return nil, postgres.MapError(err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	return values, nil
}

// Update applies an optimistic update guarded by the caller's version.
func (r *Repository) Update(ctx context.Context, q postgres.Querier, value *Party) error {
	err := q.QueryRow(ctx, `
		update party.party
		   set display_name = $4, external_ref = nullif($5, ''), kind = $6, version = version + 1, updated_at = now()
		 where id = $1 and company_id = $2 and facility_id = $3 and version = $7
		returning version, created_at, updated_at`,
		value.ID, value.CompanyID, value.FacilityID, value.DisplayName, value.ExternalRef, string(value.Kind), value.Version,
	).Scan(&value.Version, &value.CreatedAt, &value.UpdatedAt)
	if postgres.IsNoRows(err) {
		return ErrVersionConflict
	}
	return postgres.MapError(err)
}
