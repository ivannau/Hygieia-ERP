package claims

import (
	"context"
	"math"
	"strconv"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kit/temporal"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// Input carries the caller-controlled fields of a claim header and its lines.
// The tenant scope supplies the company and facility; the request never does.
type Input struct {
	PatientPartyID string
	PayerCode      string
	PayerMemberRef string
	ServiceStart   string
	ServiceEnd     string
	Currency       string
	Lines          []LineInput
}

// LineInput carries the caller-controlled fields of one claim line.
type LineInput struct {
	CodeSystem  string
	Code        string
	AmountMinor int64
	Currency    string
	SourceRef   string
}

// Service runs claim commands inside the caller's tenant scope. The caller
// supplies the querier so one unit of work stays one transaction owned by the
// HTTP shell.
type Service struct {
	repository *Repository
	querier    postgres.Querier
	generator  ids.Generator
}

// NewService wires the service.
func NewService(repository *Repository, querier postgres.Querier, generator ids.Generator) *Service {
	return &Service{repository: repository, querier: querier, generator: generator}
}

// Create validates and inserts a draft claim and its lines in the scope. The
// server assigns the claim and line identifiers, the line order, and the
// claimed total.
func (s *Service) Create(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, input Input) (*Claim, error) {
	claim := &Claim{
		ID:             s.generator.New(),
		CompanyID:      scope.CompanyID,
		FacilityID:     scope.FacilityID,
		PatientPartyID: input.PatientPartyID,
		PayerCode:      input.PayerCode,
		PayerMemberRef: input.PayerMemberRef,
		Currency:       input.Currency,
		Status:         StatusDraft,
	}
	lines, total, err := s.buildLines(input)
	if err != nil {
		return nil, err
	}
	claim.Lines = lines
	claim.ClaimedMinor = total
	if err := applyServicePeriod(claim, input); err != nil {
		return nil, err
	}
	if err := ValidateClaim(*claim); err != nil {
		return nil, err
	}
	if err := s.repository.Create(ctx, q, claim); err != nil {
		return nil, err
	}
	return claim, nil
}

// Get loads one claim aggregate inside the scope.
func (s *Service) Get(ctx context.Context, scope contracts.TenantScope, id string) (*Claim, error) {
	return s.repository.Get(ctx, s.querier, scope.CompanyID, scope.FacilityID, id)
}

// List returns at most limit claims of the scope ordered by creation time,
// starting after the cursor position.
func (s *Service) List(ctx context.Context, scope contracts.TenantScope, limit int, afterCreatedAt, afterID string) ([]Claim, error) {
	return s.repository.List(ctx, s.querier, scope.CompanyID, scope.FacilityID, limit, afterCreatedAt, afterID)
}

// Update replaces a draft claim's header and lines when version is still
// current. The repository distinguishes an absent claim, a stale version, and a
// status that no longer allows editing.
func (s *Service) Update(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, input Input) (*Claim, error) {
	claim := &Claim{
		ID:             id,
		Version:        version,
		CompanyID:      scope.CompanyID,
		FacilityID:     scope.FacilityID,
		PatientPartyID: input.PatientPartyID,
		PayerCode:      input.PayerCode,
		PayerMemberRef: input.PayerMemberRef,
		Currency:       input.Currency,
		Status:         StatusDraft,
	}
	lines, total, err := s.buildLines(input)
	if err != nil {
		return nil, err
	}
	claim.Lines = lines
	claim.ClaimedMinor = total
	if err := applyServicePeriod(claim, input); err != nil {
		return nil, err
	}
	if err := ValidateClaim(*claim); err != nil {
		return nil, err
	}
	if err := s.repository.Update(ctx, q, claim); err != nil {
		return nil, err
	}
	return claim, nil
}

// buildLines assigns each submitted line its server identity and position and
// computes the claimed total, rejecting a total that would overflow int64.
func (s *Service) buildLines(input Input) ([]ClaimLine, int64, error) {
	lines := make([]ClaimLine, 0, len(input.Lines))
	var total int64
	for index, item := range input.Lines {
		if item.AmountMinor > 0 && total > math.MaxInt64-item.AmountMinor {
			return nil, 0, errs.WithFields(ErrValidation, errs.Field{
				Pointer: "/lines/" + strconv.Itoa(index) + "/amount_minor",
				Code:    "claims.claim.amount_total_invalid",
			})
		}
		total += item.AmountMinor
		lines = append(lines, ClaimLine{
			ID:          s.generator.New(),
			LineNo:      index + 1,
			CodeSystem:  item.CodeSystem,
			Code:        item.Code,
			AmountMinor: item.AmountMinor,
			Currency:    item.Currency,
			SourceRef:   item.SourceRef,
		})
	}
	return lines, total, nil
}

// applyServicePeriod parses the submitted civil dates onto the claim. An empty
// date stays zero so ValidateClaim reports it as required; a malformed one is
// reported with its JSON pointer.
func applyServicePeriod(claim *Claim, input Input) error {
	var fields []errs.Field
	if input.ServiceStart != "" {
		parsed, err := temporal.ParseDate(input.ServiceStart)
		if err != nil {
			fields = append(fields, errs.Field{Pointer: "/service_start", Code: "claims.claim.service_start_invalid"})
		} else {
			claim.ServiceStart = parsed
		}
	}
	if input.ServiceEnd != "" {
		parsed, err := temporal.ParseDate(input.ServiceEnd)
		if err != nil {
			fields = append(fields, errs.Field{Pointer: "/service_end", Code: "claims.claim.service_end_invalid"})
		} else {
			claim.ServiceEnd = parsed
		}
	}
	if len(fields) > 0 {
		return errs.WithFields(ErrValidation, fields...)
	}
	return nil
}
