package party

import (
	"context"
	"errors"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// Input carries the caller-controlled fields of a party.
type Input struct {
	Kind        Kind
	DisplayName string
	ExternalRef string
}

// Service runs party commands inside the caller's tenant scope.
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

// Create validates and inserts a party in the scope.
func (s *Service) Create(ctx context.Context, scope contracts.TenantScope, input Input) (*Party, error) {
	value := &Party{
		ID:          s.generator.New(),
		CompanyID:   scope.CompanyID,
		FacilityID:  scope.FacilityID,
		Kind:        input.Kind,
		DisplayName: input.DisplayName,
		ExternalRef: input.ExternalRef,
	}
	if err := Validate(*value); err != nil {
		return nil, err
	}
	err := s.tx.Run(ctx, postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		return s.repository.Create(ctx, q, value)
	})
	if err != nil {
		return nil, err
	}
	return value, nil
}

// Get loads one party inside the scope.
func (s *Service) Get(ctx context.Context, scope contracts.TenantScope, id string) (*Party, error) {
	return s.repository.Get(ctx, s.querier, scope.CompanyID, scope.FacilityID, id)
}

// List returns at most limit parties of the scope after the cursor position.
func (s *Service) List(ctx context.Context, scope contracts.TenantScope, limit int, afterName, afterID string) ([]Party, error) {
	return s.repository.List(ctx, s.querier, scope.CompanyID, scope.FacilityID, limit, afterName, afterID)
}

// Update replaces the mutable fields when version is still current.
func (s *Service) Update(ctx context.Context, scope contracts.TenantScope, id string, version int64, input Input) (*Party, error) {
	value := &Party{
		ID:          id,
		CompanyID:   scope.CompanyID,
		FacilityID:  scope.FacilityID,
		Kind:        input.Kind,
		DisplayName: input.DisplayName,
		ExternalRef: input.ExternalRef,
		Version:     version,
	}
	if err := Validate(*value); err != nil {
		return nil, err
	}
	err := s.tx.Run(ctx, postgres.ReadCommitted, func(ctx context.Context, q postgres.Querier) error {
		updateErr := s.repository.Update(ctx, q, value)
		if updateErr == nil || !errors.Is(updateErr, ErrVersionConflict) {
			return updateErr
		}
		if _, readErr := s.repository.Get(ctx, q, scope.CompanyID, scope.FacilityID, id); readErr != nil {
			return readErr
		}
		return ErrVersionConflict
	})
	if err != nil {
		return nil, err
	}
	return value, nil
}
