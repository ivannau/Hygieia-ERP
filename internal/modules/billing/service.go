package billing

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// Input carries the caller-controlled fields of an invoice header and its
// lines. The tenant scope supplies the company and facility, and the service
// assigns the status, total, and timestamps; the request never does.
type Input struct {
	PayerCode    string
	EncounterRef string
	Currency     string
	Lines        []LineInput
}

// LineInput carries the caller-controlled fields of one invoice line. The
// charge is an opaque reference; this module never reads charge capture.
type LineInput struct {
	ChargeID    string
	AmountMinor int64
	Currency    string
}

// Service runs invoice commands inside the caller's tenant scope. The caller
// supplies the querier for a write so one unit of work stays one transaction
// owned by the HTTP shell.
type Service struct {
	repository *Repository
	querier    postgres.Querier
	generator  ids.Generator
	clock      clock.Clock
}

// NewService wires the service. A nil clock falls back to the system clock so a
// caller that only reads or maintains drafts need not supply one.
func NewService(repository *Repository, querier postgres.Querier, generator ids.Generator, wall clock.Clock) *Service {
	if wall == nil {
		wall = clock.System{}
	}
	return &Service{repository: repository, querier: querier, generator: generator, clock: wall}
}

// Create validates and inserts a draft invoice and its lines in the scope. The
// server assigns the invoice and line identifiers and the total.
func (s *Service) Create(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, input Input) (*Invoice, error) {
	invoice := &Invoice{
		ID:           s.generator.New(),
		CompanyID:    scope.CompanyID,
		FacilityID:   scope.FacilityID,
		EncounterRef: input.EncounterRef,
		PayerCode:    input.PayerCode,
		Status:       StatusDraft,
		Currency:     input.Currency,
	}
	lines, total, err := s.buildLines(input)
	if err != nil {
		return nil, err
	}
	invoice.Lines = lines
	invoice.TotalMinor = total
	if err := ValidateInvoice(*invoice); err != nil {
		return nil, err
	}
	if err := s.repository.Create(ctx, q, invoice); err != nil {
		return nil, err
	}
	return invoice, nil
}

// Get loads one invoice aggregate inside the scope.
func (s *Service) Get(ctx context.Context, scope contracts.TenantScope, id string) (*Invoice, error) {
	return s.repository.Get(ctx, s.querier, scope.CompanyID, scope.FacilityID, id)
}

// List returns at most limit invoice headers of the scope ordered by creation
// time, starting after the cursor position.
func (s *Service) List(ctx context.Context, scope contracts.TenantScope, limit int, afterCreatedAt, afterID string) ([]Invoice, error) {
	return s.repository.List(ctx, s.querier, scope.CompanyID, scope.FacilityID, limit, afterCreatedAt, afterID)
}

// Update replaces a draft invoice's header and lines when version is still
// current. The repository distinguishes an absent invoice, a stale version, and
// a status that no longer allows editing.
func (s *Service) Update(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, input Input) (*Invoice, error) {
	invoice := &Invoice{
		ID:           id,
		Version:      version,
		CompanyID:    scope.CompanyID,
		FacilityID:   scope.FacilityID,
		EncounterRef: input.EncounterRef,
		PayerCode:    input.PayerCode,
		Status:       StatusDraft,
		Currency:     input.Currency,
	}
	lines, total, err := s.buildLines(input)
	if err != nil {
		return nil, err
	}
	invoice.Lines = lines
	invoice.TotalMinor = total
	if err := ValidateInvoice(*invoice); err != nil {
		return nil, err
	}
	if err := s.repository.Update(ctx, q, invoice); err != nil {
		return nil, err
	}
	return invoice, nil
}

// Issue moves a draft invoice to issued when version is still current. The
// invoice must have a positive total, and issued_at comes from the injected
// clock. A stale version is reported before the status or line requirements.
func (s *Service) Issue(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64) (int64, error) {
	invoice, err := s.repository.Get(ctx, q, scope.CompanyID, scope.FacilityID, id)
	if err != nil {
		return 0, err
	}
	if invoice.Version != version {
		return 0, ErrVersionConflict
	}
	if !CanTransition(invoice.Status, StatusIssued) {
		return 0, ErrStatusConflict
	}
	if err := ValidateIssue(*invoice); err != nil {
		return 0, err
	}
	return s.repository.Issue(ctx, q, invoice, s.transitionTime())
}

// Void voids a draft or issued invoice when version is still current. A stale
// version is reported before the status check.
func (s *Service) Void(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64) (int64, error) {
	invoice, err := s.repository.Get(ctx, q, scope.CompanyID, scope.FacilityID, id)
	if err != nil {
		return 0, err
	}
	if invoice.Version != version {
		return 0, ErrVersionConflict
	}
	if !CanTransition(invoice.Status, StatusVoid) {
		return 0, ErrStatusConflict
	}
	return s.repository.Void(ctx, q, invoice)
}

// transitionTime reads the injected clock for a lifecycle timestamp in UTC. The
// database writes created_at itself; the schema has no updated_at column.
func (s *Service) transitionTime() time.Time { return s.clock.Now().UTC() }

// buildLines assigns each submitted line its server identity and computes the
// total, rejecting a total that would overflow int64.
func (s *Service) buildLines(input Input) ([]InvoiceLine, int64, error) {
	lines := make([]InvoiceLine, 0, len(input.Lines))
	var total int64
	for index, item := range input.Lines {
		if item.AmountMinor > 0 && total > math.MaxInt64-item.AmountMinor {
			return nil, 0, errs.WithFields(ErrValidation, errs.Field{
				Pointer: "/lines/" + strconv.Itoa(index) + "/amount_minor",
				Code:    "billing.invoice.amount_total_invalid",
			})
		}
		total += item.AmountMinor
		lines = append(lines, InvoiceLine{
			ID:          s.generator.New(),
			ChargeID:    item.ChargeID,
			AmountMinor: item.AmountMinor,
			Currency:    item.Currency,
		})
	}
	return lines, total, nil
}
