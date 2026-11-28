package org

import (
	"context"

	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// Repository reads and writes the org schema. It never opens a transaction; the
// caller supplies the querier so one unit of work stays one transaction.
type Repository struct{}

// NewRepository returns a repository.
func NewRepository() *Repository { return &Repository{} }

// CreateCompany inserts a company and fills its server-side fields.
func (r *Repository) CreateCompany(ctx context.Context, q postgres.Querier, company *Company) error {
	err := q.QueryRow(ctx, `
		insert into org.company (id, code, name)
		values ($1, $2, $3)
		returning version, created_at`,
		company.ID, company.Code, company.Name,
	).Scan(&company.Version, &company.CreatedAt)
	return postgres.MapError(err)
}

// GetCompany loads one company.
func (r *Repository) GetCompany(ctx context.Context, q postgres.Querier, id string) (*Company, error) {
	company := &Company{}
	err := q.QueryRow(ctx, `
		select id, code, name, version, created_at
		  from org.company
		 where id = $1`, id,
	).Scan(&company.ID, &company.Code, &company.Name, &company.Version, &company.CreatedAt)
	if postgres.IsNoRows(err) {
		return nil, ErrCompanyNotFound
	}
	if err != nil {
		return nil, postgres.MapError(err)
	}
	return company, nil
}

// ListCompanies returns at most limit companies ordered by code, starting after
// afterCode when it is not empty. The caller reads one extra row to detect a
// further page.
func (r *Repository) ListCompanies(ctx context.Context, q postgres.Querier, limit int, afterCode string) ([]Company, error) {
	rows, err := q.Query(ctx, `
		select id, code, name, version, created_at
		  from org.company
		 where code > $1
		 order by code
		 limit $2`, afterCode, limit)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	companies := make([]Company, 0, 8)
	for rows.Next() {
		var company Company
		if err := rows.Scan(&company.ID, &company.Code, &company.Name, &company.Version, &company.CreatedAt); err != nil {
			return nil, postgres.MapError(err)
		}
		companies = append(companies, company)
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	return companies, nil
}

// UpdateCompany replaces the mutable fields when the caller's version is still
// current, and returns ErrVersionConflict otherwise.
func (r *Repository) UpdateCompany(ctx context.Context, q postgres.Querier, company *Company) error {
	err := q.QueryRow(ctx, `
		update org.company
		   set code = $2, name = $3, version = version + 1
		 where id = $1 and version = $4
		returning version, created_at`,
		company.ID, company.Code, company.Name, company.Version,
	).Scan(&company.Version, &company.CreatedAt)
	if postgres.IsNoRows(err) {
		return ErrVersionConflict
	}
	return postgres.MapError(err)
}

// CreateFacility inserts a facility under its company.
func (r *Repository) CreateFacility(ctx context.Context, q postgres.Querier, facility *Facility) error {
	err := q.QueryRow(ctx, `
		insert into org.facility (id, company_id, code, name, timezone)
		values ($1, $2, $3, $4, $5)
		returning version, created_at`,
		facility.ID, facility.CompanyID, facility.Code, facility.Name, facility.Timezone,
	).Scan(&facility.Version, &facility.CreatedAt)
	return postgres.MapError(err)
}

// GetFacility loads one facility.
func (r *Repository) GetFacility(ctx context.Context, q postgres.Querier, id string) (*Facility, error) {
	facility := &Facility{}
	err := q.QueryRow(ctx, `
		select id, company_id, code, name, timezone, version, created_at
		  from org.facility
		 where id = $1`, id,
	).Scan(&facility.ID, &facility.CompanyID, &facility.Code, &facility.Name, &facility.Timezone, &facility.Version, &facility.CreatedAt)
	if postgres.IsNoRows(err) {
		return nil, ErrCompanyNotFound
	}
	if err != nil {
		return nil, postgres.MapError(err)
	}
	return facility, nil
}

// UpdateFacility applies an optimistic update guarded by the caller's version.
func (r *Repository) UpdateFacility(ctx context.Context, q postgres.Querier, facility *Facility) error {
	err := q.QueryRow(ctx, `
		update org.facility
		   set code = $2, name = $3, timezone = $4, version = version + 1
		 where id = $1 and version = $5
		returning version`,
		facility.ID, facility.Code, facility.Name, facility.Timezone, facility.Version,
	).Scan(&facility.Version)
	if postgres.IsNoRows(err) {
		return ErrVersionConflict
	}
	return postgres.MapError(err)
}
