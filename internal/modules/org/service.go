package org

import (
	"context"
	"errors"

	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// Service runs org commands. Every write is one transaction; every read uses
// the pool querier.
type Service struct {
	repository *Repository
	querier    postgres.Querier
	tx         *postgres.TxManager
	generator  ids.Generator
}

// NewService wires the service.
func NewService(repository *Repository, querier postgres.Querier, tx *postgres.TxManager, generator ids.Generator) *Service {
	return &Service{repository: repository, querier: querier, tx: tx, generator: generator}
}

// CreateCompany validates and inserts a company.
func (s *Service) CreateCompany(ctx context.Context, code, name string) (*Company, error) {
	company := &Company{ID: s.generator.New(), Code: code, Name: name}
	if err := ValidateCompany(*company); err != nil {
		return nil, err
	}
	err := s.tx.Run(ctx, postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		return s.repository.CreateCompany(ctx, q, company)
	})
	if err != nil {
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

// UpdateCompany replaces the mutable fields when version is still current. When
// no row matches, it distinguishes an absent company from a stale version in
// the same transaction so the client gets 404 rather than a retry loop.
func (s *Service) UpdateCompany(ctx context.Context, id string, version int64, code, name string) (*Company, error) {
	company := &Company{ID: id, Code: code, Name: name, Version: version}
	if err := ValidateCompany(*company); err != nil {
		return nil, err
	}
	err := s.tx.Run(ctx, postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		updateErr := s.repository.UpdateCompany(ctx, q, company)
		if updateErr == nil || !errors.Is(updateErr, ErrVersionConflict) {
			return updateErr
		}
		if _, readErr := s.repository.GetCompany(ctx, q, id); readErr != nil {
			return readErr
		}
		return ErrVersionConflict
	})
	if err != nil {
		return nil, err
	}
	return company, nil
}
