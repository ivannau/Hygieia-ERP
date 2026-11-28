package org

import (
	"context"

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

// ListCompanies returns every company.
func (s *Service) ListCompanies(ctx context.Context) ([]Company, error) {
	return s.repository.ListCompanies(ctx, s.querier)
}

// UpdateCompany replaces the mutable fields when version is still current.
func (s *Service) UpdateCompany(ctx context.Context, id string, version int64, code, name string) (*Company, error) {
	company := &Company{ID: id, Code: code, Name: name, Version: version}
	if err := ValidateCompany(*company); err != nil {
		return nil, err
	}
	err := s.tx.Run(ctx, postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		return s.repository.UpdateCompany(ctx, q, company)
	})
	if err != nil {
		return nil, err
	}
	return company, nil
}
