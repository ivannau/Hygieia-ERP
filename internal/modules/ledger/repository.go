package ledger

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// accountColumns is the account projection shared by reads.
const accountColumns = `id, version, company_id, code, name, kind, created_at`

// fiscalPeriodColumns is the fiscal period projection shared by reads.
const fiscalPeriodColumns = `company_id, version, period, status, closed_at`

// journalColumns is the journal header projection shared by reads.
const journalColumns = `id, company_id, facility_id, period, source, source_id, posted_at`

// Repository reads and writes the ledger schema. It never opens a transaction;
// the caller supplies the querier so one unit of work stays one transaction.
type Repository struct{}

// NewRepository returns a repository.
func NewRepository() *Repository { return &Repository{} }

// CreateAccount inserts an account and fills its server-side fields. A duplicate
// company code is reported as the declared account code conflict.
func (r *Repository) CreateAccount(ctx context.Context, q postgres.Querier, account *Account) error {
	err := q.QueryRow(ctx, `
		insert into ledger.account (id, company_id, code, name, kind)
		values ($1, $2, $3, $4, $5)
		returning version, created_at`,
		account.ID, account.CompanyID, account.Code, account.Name, string(account.Kind),
	).Scan(&account.Version, &account.CreatedAt)
	if err != nil {
		return mapWriteError(err, ErrAccountCodeConflict)
	}
	return nil
}

// GetAccount loads one account inside the company scope, reporting an absent
// account as the declared not-found error.
func (r *Repository) GetAccount(ctx context.Context, q postgres.Querier, companyID, id string) (*Account, error) {
	account := &Account{}
	err := q.QueryRow(ctx, `
		select `+accountColumns+`
		  from ledger.account
		 where id = $1 and company_id = $2`, id, companyID,
	).Scan(&account.ID, &account.Version, &account.CompanyID, &account.Code, &account.Name,
		&account.Kind, &account.CreatedAt)
	if postgres.IsNoRows(err) {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, postgres.MapError(err)
	}
	return account, nil
}

// ListAccounts returns at most limit accounts of one company ordered by code and
// identifier, starting after the cursor position. The caller reads one extra row
// to detect a further page.
func (r *Repository) ListAccounts(ctx context.Context, q postgres.Querier, companyID string, limit int, afterCode, afterID string) ([]Account, error) {
	rows, err := q.Query(ctx, `
		select `+accountColumns+`
		  from ledger.account
		 where company_id = $1
		   and (code, id) > ($2, $3)
		 order by code, id
		 limit $4`, companyID, afterCode, afterID, limit)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	accounts := make([]Account, 0, 16)
	for rows.Next() {
		var account Account
		if err := rows.Scan(&account.ID, &account.Version, &account.CompanyID, &account.Code,
			&account.Name, &account.Kind, &account.CreatedAt); err != nil {
			return nil, postgres.MapError(err)
		}
		accounts = append(accounts, account)
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	return accounts, nil
}

// OpenFiscalPeriod inserts a period in the open state. An already recorded
// period is reported as the declared period conflict.
func (r *Repository) OpenFiscalPeriod(ctx context.Context, q postgres.Querier, period *FiscalPeriod) error {
	err := q.QueryRow(ctx, `
		insert into ledger.fiscal_period (company_id, period, status)
		values ($1, $2, 'open')
		returning version`,
		period.CompanyID, period.Period,
	).Scan(&period.Version)
	if err != nil {
		return mapWriteError(err, ErrPeriodExists)
	}
	return nil
}

// GetFiscalPeriod loads one fiscal period inside the company scope, reporting an
// absent period as the declared not-found error.
func (r *Repository) GetFiscalPeriod(ctx context.Context, q postgres.Querier, companyID, period string) (*FiscalPeriod, error) {
	record := &FiscalPeriod{}
	err := q.QueryRow(ctx, `
		select `+fiscalPeriodColumns+`
		  from ledger.fiscal_period
		 where company_id = $1 and period = $2`, companyID, period,
	).Scan(&record.CompanyID, &record.Version, &record.Period, &record.Status, &record.ClosedAt)
	if postgres.IsNoRows(err) {
		return nil, ErrPeriodNotFound
	}
	if err != nil {
		return nil, postgres.MapError(err)
	}
	return record, nil
}

// ListFiscalPeriods returns at most limit periods of one company ordered by
// period, starting after the cursor position. The caller reads one extra row to
// detect a further page.
func (r *Repository) ListFiscalPeriods(ctx context.Context, q postgres.Querier, companyID string, limit int, afterPeriod string) ([]FiscalPeriod, error) {
	rows, err := q.Query(ctx, `
		select `+fiscalPeriodColumns+`
		  from ledger.fiscal_period
		 where company_id = $1 and period > $2
		 order by period
		 limit $3`, companyID, afterPeriod, limit)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	periods := make([]FiscalPeriod, 0, 16)
	for rows.Next() {
		var record FiscalPeriod
		if err := rows.Scan(&record.CompanyID, &record.Version, &record.Period, &record.Status,
			&record.ClosedAt); err != nil {
			return nil, postgres.MapError(err)
		}
		periods = append(periods, record)
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	return periods, nil
}

// CloseFiscalPeriod closes an open period when the caller's version is current.
// It locks the period row before deciding so a concurrent posting holds the same
// row and cannot observe, then bypass, the close. A zero-row update cannot
// happen while the lock is held; it is reported as a stale precondition rather
// than guessed.
func (r *Repository) CloseFiscalPeriod(ctx context.Context, q postgres.Querier, companyID, period string, version int64) (int64, error) {
	var currentVersion int64
	var status FiscalPeriodStatus
	err := q.QueryRow(ctx, `
		select version, status
		  from ledger.fiscal_period
		 where company_id = $1 and period = $2
		   for update`, companyID, period,
	).Scan(&currentVersion, &status)
	if postgres.IsNoRows(err) {
		return 0, ErrPeriodNotFound
	}
	if err != nil {
		return 0, postgres.MapError(err)
	}
	if currentVersion != version {
		return 0, ErrPeriodVersionConflict
	}
	if !CanClosePeriod(status) {
		return 0, ErrPeriodClosed
	}
	var closedVersion int64
	err = q.QueryRow(ctx, `
		update ledger.fiscal_period
		   set status = 'closed',
		       closed_at = now(),
		       version = version + 1
		 where company_id = $1 and period = $2 and version = $3 and status = 'open'
		returning version`, companyID, period, version,
	).Scan(&closedVersion)
	if postgres.IsNoRows(err) {
		return 0, ErrPeriodVersionConflict
	}
	if err != nil {
		return 0, mapWriteError(err, ErrPeriodClosed)
	}
	return closedVersion, nil
}

// PostJournal posts a balanced journal into an open fiscal period. It locks the
// period row, checks the open state, and only then appends the journal and its
// lines, so a close that owns the same row either sees an already posted journal
// or makes this posting fail with the declared period error. Journal and lines
// are append-only: nothing here updates or deletes them.
func (r *Repository) PostJournal(ctx context.Context, q postgres.Querier, journal *Journal) error {
	var status FiscalPeriodStatus
	err := q.QueryRow(ctx, `
		select status
		  from ledger.fiscal_period
		 where company_id = $1 and period = $2
		   for update`, journal.CompanyID, journal.Period,
	).Scan(&status)
	if postgres.IsNoRows(err) {
		return ErrPeriodNotFound
	}
	if err != nil {
		return postgres.MapError(err)
	}
	if status != PeriodOpen {
		return ErrPeriodClosed
	}
	err = q.QueryRow(ctx, `
		insert into ledger.journal (id, company_id, facility_id, period, source, source_id)
		values ($1, $2, $3, $4, $5, $6)
		returning posted_at`,
		journal.ID, journal.CompanyID, journal.FacilityID, journal.Period, journal.Source, journal.SourceID,
	).Scan(&journal.PostedAt)
	if err != nil {
		return mapWriteError(err, ErrJournalSourceConflict)
	}
	for index := range journal.Lines {
		line := &journal.Lines[index]
		line.JournalID = journal.ID
		tag, err := q.Exec(ctx, `
			insert into ledger.journal_line (id, journal_id, account_id, debit_minor, credit_minor, currency)
			select $1, $2, a.id, $3, $4, $5
			  from ledger.account a
			 where a.id = $6 and a.company_id = $7`,
			line.ID, journal.ID, line.DebitMinor, line.CreditMinor, line.Currency, line.AccountID, journal.CompanyID)
		if err != nil {
			return mapWriteError(err, ErrJournalWriteConflict)
		}
		if tag.RowsAffected() == 0 {
			return errs.WithFields(ErrJournalAccountNotFound, errs.Field{
				Pointer: "/lines/" + strconv.Itoa(index) + "/account_id",
				Code:    "ledger.journal.account_not_found",
			})
		}
	}
	return nil
}

// GetJournal loads one journal header and its lines inside the scope, reporting
// an absent journal as the declared not-found error.
func (r *Repository) GetJournal(ctx context.Context, q postgres.Querier, companyID, facilityID, id string) (*Journal, error) {
	rows, err := q.Query(ctx, `
		select h.id, h.company_id, h.facility_id, h.period, h.source, h.source_id, h.posted_at,
		       coalesce(l.id, ''), coalesce(l.account_id, ''), coalesce(l.debit_minor, 0),
		       coalesce(l.credit_minor, 0), coalesce(l.currency, '')
		  from (select `+journalColumns+`
		          from ledger.journal
		         where id = $1 and company_id = $2 and facility_id = $3) h
		  left join ledger.journal_line l on l.journal_id = h.id
		 order by l.id`, id, companyID, facilityID)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	var journal *Journal
	for rows.Next() {
		if journal == nil {
			journal = &Journal{}
		}
		var line JournalLine
		if err := rows.Scan(&journal.ID, &journal.CompanyID, &journal.FacilityID, &journal.Period,
			&journal.Source, &journal.SourceID, &journal.PostedAt, &line.ID, &line.AccountID,
			&line.DebitMinor, &line.CreditMinor, &line.Currency); err != nil {
			return nil, postgres.MapError(err)
		}
		if line.ID != "" {
			line.JournalID = journal.ID
			journal.Lines = append(journal.Lines, line)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	if journal == nil {
		return nil, ErrJournalNotFound
	}
	return journal, nil
}

// ListJournals returns at most limit journal headers of one scope ordered by
// posting time, newest first, starting after the cursor position. The caller
// reads one extra row to detect a further page.
func (r *Repository) ListJournals(ctx context.Context, q postgres.Querier, companyID, facilityID string, limit int, afterPostedAt, afterID string) ([]Journal, error) {
	// A nil parameter keeps the first page free of a cursor predicate without
	// casting an empty string to a timestamp.
	var after any
	if afterPostedAt != "" {
		after = afterPostedAt
	}
	rows, err := q.Query(ctx, `
		select `+journalColumns+`
		  from ledger.journal
		 where company_id = $1 and facility_id = $2
		   and ($3::timestamptz is null or (posted_at, id) < ($3::timestamptz, $4))
		 order by posted_at desc, id desc
		 limit $5`, companyID, facilityID, after, afterID, limit)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	journals := make([]Journal, 0, 16)
	for rows.Next() {
		var journal Journal
		if err := rows.Scan(&journal.ID, &journal.CompanyID, &journal.FacilityID, &journal.Period,
			&journal.Source, &journal.SourceID, &journal.PostedAt); err != nil {
			return nil, postgres.MapError(err)
		}
		journals = append(journals, journal)
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	return journals, nil
}

// mapWriteError keeps a write failure inside the declared ledger error set: no
// storage.* code may leave the repository. Retryable driver failures are the
// exception and must pass through untouched so postgres.TxManager.Run can retry
// them. A unique violation is the caller-supplied conflict; a check or
// foreign-key violation means the write was invalid.
func mapWriteError(err error, conflict error) error {
	if postgres.Retryable(err) {
		return err
	}
	if postgres.IsUniqueViolation(err) {
		return conflict
	}
	mapped := postgres.MapError(err)
	var classified *errs.Error
	if !errors.As(mapped, &classified) || !strings.HasPrefix(classified.Code, "storage.") {
		return mapped
	}
	if classified.Kind == errs.KindInvalid {
		return ErrValidation
	}
	return conflict
}
