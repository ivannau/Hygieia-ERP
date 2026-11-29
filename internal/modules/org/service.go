package org

import (
	"context"
	"errors"

	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// Service runs org commands. The caller supplies the querier so one unit of
// work stays one transaction owned by the HTTP shell.
type Service struct {
	repository *Repository
	querier    postgres.Querier
	generator  ids.Generator
}

// NewService wires the service.
func NewService(repository *Repository, querier postgres.Querier, generator ids.Generator) *Service {
	return &Service{repository: repository, querier: querier, generator: generator}
}

// CreateCompany validates and inserts a company inside the caller's transaction.
func (s *Service) CreateCompany(ctx context.Context, q postgres.Querier, code, name string) (*Company, error) {
	company := &Company{ID: s.generator.New(), Code: code, Name: name}
	if err := ValidateCompany(*company); err != nil {
		return nil, err
	}
	if err := s.repository.CreateCompany(ctx, q, company); err != nil {
		return nil, err
	}
	return company, nil
}

// GetCompany loads one company.
func (s *Service) GetCompany(ctx context.Context, id string) (*Company, error) {
	return s.repository.GetCompany(ctx, s.querier, id)
}

// ListCompanies returns at most limit companies after the cursor position.
func (s *Service) ListCompanies(ctx context.Context, limit int, afterCode, afterID string) ([]Company, error) {
	return s.repository.ListCompanies(ctx, s.querier, limit, afterCode)
}

// UpdateCompany replaces the mutable fields when version is still current. A
// zero-row update distinguishes an absent company from a stale version inside
// the caller's transaction.
func (s *Service) UpdateCompany(ctx context.Context, q postgres.Querier, id string, version int64, code, name string) (*Company, error) {
	company := &Company{ID: id, Code: code, Name: name, Version: version}
	if err := ValidateCompany(*company); err != nil {
		return nil, err
	}
	updateErr := s.repository.UpdateCompany(ctx, q, company)
	if updateErr == nil {
		return company, nil
	}
	if !errors.Is(updateErr, ErrVersionConflict) {
		return nil, updateErr
	}
	if _, readErr := s.repository.GetCompany(ctx, q, id); readErr != nil {
		return nil, readErr
	}
	return nil, ErrVersionConflict
}
