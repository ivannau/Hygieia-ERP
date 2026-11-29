package ledger

import (
	"context"
	"strings"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// AccountInput carries the caller-controlled fields of an account. The tenant
// scope supplies the company; the request never does.
type AccountInput struct {
	Code string
	Name string
	Kind AccountKind
}

// JournalLineInput carries the caller-controlled fields of one journal line.
// Exactly one of DebitMinor and CreditMinor must be positive.
type JournalLineInput struct {
	AccountID   string
	DebitMinor  int64
	CreditMinor int64
	Currency    string
}

// JournalInput carries the caller-controlled fields of a journal posting. The
// tenant scope supplies the company and facility; the request never does.
type JournalInput struct {
	Period   string
	Source   string
	SourceID string
	Lines    []JournalLineInput
}

// Service runs ledger commands inside the caller's tenant scope. The caller
// supplies the querier for a write so one unit of work stays one transaction
// owned by the HTTP shell.
type Service struct {
	repository *Repository
	querier    postgres.Querier
	generator  ids.Generator
}

// NewService wires the service.
func NewService(repository *Repository, querier postgres.Querier, generator ids.Generator) *Service {
	return &Service{repository: repository, querier: querier, generator: generator}
}

// CreateAccount validates and inserts an account in the scope. The server
// assigns the identifier and records the company the scope supplies; the code
// and name are trimmed before storage so one account code has one spelling.
func (s *Service) CreateAccount(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, input AccountInput) (*Account, error) {
	account := &Account{
		ID:        s.generator.New(),
		CompanyID: scope.CompanyID,
		Code:      strings.TrimSpace(input.Code),
		Name:      strings.TrimSpace(input.Name),
		Kind:      input.Kind,
	}
	if err := ValidateAccount(*account); err != nil {
		return nil, err
	}
	if err := s.repository.CreateAccount(ctx, q, account); err != nil {
		return nil, err
	}
	return account, nil
}

// GetAccount loads one account inside the company scope.
func (s *Service) GetAccount(ctx context.Context, scope contracts.TenantScope, id string) (*Account, error) {
	return s.repository.GetAccount(ctx, s.querier, scope.CompanyID, id)
}

// ListAccounts returns at most limit accounts of the company ordered by code,
// starting after the cursor position.
func (s *Service) ListAccounts(ctx context.Context, scope contracts.TenantScope, limit int, afterCode, afterID string) ([]Account, error) {
	return s.repository.ListAccounts(ctx, s.querier, scope.CompanyID, limit, afterCode, afterID)
}

// OpenFiscalPeriod validates the period label and records it open in the
// company scope.
func (s *Service) OpenFiscalPeriod(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, period string) (*FiscalPeriod, error) {
	period = strings.TrimSpace(period)
	if err := ValidateFiscalPeriod(period); err != nil {
		return nil, err
	}
	opened := &FiscalPeriod{CompanyID: scope.CompanyID, Period: period, Status: PeriodOpen}
	if err := s.repository.OpenFiscalPeriod(ctx, q, opened); err != nil {
		return nil, err
	}
	return opened, nil
}

// GetFiscalPeriod loads one fiscal period inside the company scope.
func (s *Service) GetFiscalPeriod(ctx context.Context, scope contracts.TenantScope, period string) (*FiscalPeriod, error) {
	return s.repository.GetFiscalPeriod(ctx, s.querier, scope.CompanyID, strings.TrimSpace(period))
}

// ListFiscalPeriods returns at most limit periods of the company ordered by
// period, starting after the cursor position.
func (s *Service) ListFiscalPeriods(ctx context.Context, scope contracts.TenantScope, limit int, afterPeriod string) ([]FiscalPeriod, error) {
	return s.repository.ListFiscalPeriods(ctx, s.querier, scope.CompanyID, limit, afterPeriod)
}

// CloseFiscalPeriod closes an open period when version is still current. The
// repository locks the period row before deciding, so a concurrent close or
// posting cannot interleave with the transition.
func (s *Service) CloseFiscalPeriod(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, period string, version int64) (int64, error) {
	return s.repository.CloseFiscalPeriod(ctx, q, scope.CompanyID, strings.TrimSpace(period), version)
}

// PostJournal validates and posts a balanced journal to an open fiscal period
// inside the scope. The server assigns the journal and line identifiers and
// records the company and facility the scope supplies; the period lock is held
// until the caller's transaction ends.
func (s *Service) PostJournal(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, input JournalInput) (*Journal, error) {
	journal := &Journal{
		ID:         s.generator.New(),
		CompanyID:  scope.CompanyID,
		FacilityID: scope.FacilityID,
		Period:     strings.TrimSpace(input.Period),
		Source:     strings.TrimSpace(input.Source),
		SourceID:   strings.TrimSpace(input.SourceID),
	}
	journal.Lines = make([]JournalLine, 0, len(input.Lines))
	for _, line := range input.Lines {
		journal.Lines = append(journal.Lines, JournalLine{
			ID:          s.generator.New(),
			AccountID:   strings.TrimSpace(line.AccountID),
			DebitMinor:  line.DebitMinor,
			CreditMinor: line.CreditMinor,
			Currency:    strings.TrimSpace(line.Currency),
		})
	}
	if err := ValidateJournal(*journal); err != nil {
		return nil, err
	}
	if err := s.repository.PostJournal(ctx, q, journal); err != nil {
		return nil, err
	}
	return journal, nil
}

// GetJournal loads one journal and its lines inside the scope.
func (s *Service) GetJournal(ctx context.Context, scope contracts.TenantScope, id string) (*Journal, error) {
	return s.repository.GetJournal(ctx, s.querier, scope.CompanyID, scope.FacilityID, id)
}

// ListJournals returns at most limit journals of the scope ordered by posting
// time, newest first, starting after the cursor position.
func (s *Service) ListJournals(ctx context.Context, scope contracts.TenantScope, limit int, afterPostedAt, afterID string) ([]Journal, error) {
	return s.repository.ListJournals(ctx, s.querier, scope.CompanyID, scope.FacilityID, limit, afterPostedAt, afterID)
}
