package claims

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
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

// DiagnosisInput carries one caller-controlled coded diagnosis. The server
// assigns its identifier and its one-based sequence from the submitted order.
type DiagnosisInput struct {
	System  string
	Code    string
	Primary bool
}

// Service runs claim commands inside the caller's tenant scope. The caller
// supplies the querier so one unit of work stays one transaction owned by the
// HTTP shell.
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

// Submit moves a draft claim to submitted when version is still current and the
// submit prerequisites hold: the claim is a draft, it has a line with a positive
// claimed total, and it has a primary diagnosis. submitted_at comes from the
// injected clock.
func (s *Service) Submit(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, payerRef string) (int64, error) {
	claim, err := s.repository.Get(ctx, q, scope.CompanyID, scope.FacilityID, id)
	if err != nil {
		return 0, err
	}
	if claim.Version != version {
		return 0, ErrVersionConflict
	}
	if !CanTransition(claim.Status, StatusSubmitted) {
		return 0, ErrStatusConflict
	}
	hasPrimaryDiagnosis, err := s.repository.HasPrimaryDiagnosis(ctx, q, scope.CompanyID, scope.FacilityID, id)
	if err != nil {
		return 0, err
	}
	if err := ValidateSubmission(*claim, hasPrimaryDiagnosis); err != nil {
		return 0, err
	}
	return s.repository.Submit(ctx, q, claim, strings.TrimSpace(payerRef), s.transitionTime())
}

// Decide records the payer's adjudication of a submitted claim when version is
// still current. The decision must be accepted with an approved amount within
// the claimed total or rejected with no approved amount. decided_at comes from
// the injected clock.
func (s *Service) Decide(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, decision Decision, approvedMinor *int64, payerRef string) (int64, error) {
	claim, err := s.repository.Get(ctx, q, scope.CompanyID, scope.FacilityID, id)
	if err != nil {
		return 0, err
	}
	if claim.Version != version {
		return 0, ErrVersionConflict
	}
	if err := ValidateDecision(*claim, decision, approvedMinor); err != nil {
		return 0, err
	}
	if !CanTransition(claim.Status, decision.Status()) {
		return 0, ErrStatusConflict
	}
	return s.repository.Decide(ctx, q, claim, decision.Status(), approvedMinor, strings.TrimSpace(payerRef), s.transitionTime())
}

// Void voids a draft claim when version is still current. It writes no
// submission or decision timestamp.
func (s *Service) Void(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64) (int64, error) {
	claim, err := s.repository.Get(ctx, q, scope.CompanyID, scope.FacilityID, id)
	if err != nil {
		return 0, err
	}
	if claim.Version != version {
		return 0, ErrVersionConflict
	}
	if !CanTransition(claim.Status, StatusVoid) {
		return 0, ErrStatusConflict
	}
	return s.repository.Void(ctx, q, claim)
}

// transitionTime reads the injected clock for a lifecycle timestamp in UTC.
// updated_at stays database time.
func (s *Service) transitionTime() time.Time { return s.clock.Now().UTC() }

// GetDiagnoses loads one claim's coded diagnoses and claim version inside the
// scope.
func (s *Service) GetDiagnoses(ctx context.Context, scope contracts.TenantScope, id string) (*DiagnosisSet, error) {
	return s.repository.GetDiagnoses(ctx, s.querier, scope.CompanyID, scope.FacilityID, id)
}

// ReplaceDiagnoses replaces a draft claim's coded diagnoses when version is
// still current. It trims the submitted system and code before validation and
// storage, assigns each row its server identity and one-based sequence from the
// submitted order, and returns the set at the bumped claim version.
func (s *Service) ReplaceDiagnoses(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, input []DiagnosisInput) (*DiagnosisSet, error) {
	diagnoses := make([]ClaimDiagnosis, 0, len(input))
	for index, item := range input {
		diagnoses = append(diagnoses, ClaimDiagnosis{
			ID:       s.generator.New(),
			ClaimID:  id,
			System:   strings.TrimSpace(item.System),
			Code:     strings.TrimSpace(item.Code),
			Sequence: index + 1,
			Primary:  item.Primary,
		})
	}
	if err := ValidateDiagnoses(diagnoses); err != nil {
		return nil, err
	}
	claim := &Claim{
		ID:         id,
		Version:    version,
		CompanyID:  scope.CompanyID,
		FacilityID: scope.FacilityID,
		Status:     StatusDraft,
	}
	replaced, err := s.repository.ReplaceDiagnoses(ctx, q, claim, diagnoses)
	if err != nil {
		return nil, err
	}
	return &DiagnosisSet{ClaimID: id, Version: replaced, Diagnoses: diagnoses}, nil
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
