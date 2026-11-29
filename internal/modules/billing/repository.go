package billing

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// invoiceColumns is the header projection shared by reads. The billing schema
// records created_at but no updated_at, so a header carries no update instant.
const invoiceColumns = `id, version, company_id, facility_id, coalesce(encounter_ref, ''),
	payer_code, status, currency, total_minor, issued_at, created_at`

// rowScanner is the scan surface shared by pgx.Row and pgx.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// Repository reads and writes the billing schema. It never opens a transaction;
// the caller supplies the querier so one unit of work stays one transaction.
type Repository struct{}

// NewRepository returns a repository.
func NewRepository() *Repository { return &Repository{} }

// Create inserts a draft invoice header and its lines, filling their server-side
// fields.
func (r *Repository) Create(ctx context.Context, q postgres.Querier, invoice *Invoice) error {
	err := q.QueryRow(ctx, `
		insert into billing.invoice (
			id, company_id, facility_id, encounter_ref, payer_code, status, currency, total_minor)
		values ($1, $2, $3, nullif($4, ''), $5, $6, $7, $8)
		returning version, created_at`,
		invoice.ID, invoice.CompanyID, invoice.FacilityID, invoice.EncounterRef, invoice.PayerCode,
		string(invoice.Status), invoice.Currency, invoice.TotalMinor,
	).Scan(&invoice.Version, &invoice.CreatedAt)
	if err != nil {
		return mapWriteError(err)
	}
	return r.insertLines(ctx, q, invoice)
}

// Get loads one invoice aggregate inside a tenant scope. The header and its
// lines are read in one statement so a concurrent replacement cannot pair one
// version's header with another version's lines.
func (r *Repository) Get(ctx context.Context, q postgres.Querier, companyID, facilityID, id string) (*Invoice, error) {
	rows, err := q.Query(ctx, `
		select h.*,
		       coalesce(l.id, ''), coalesce(l.version, 0), coalesce(l.invoice_id, ''),
		       coalesce(l.charge_id, ''), coalesce(l.amount_minor, 0), coalesce(l.currency, '')
		  from (select `+invoiceColumns+`
		          from billing.invoice
		         where id = $1 and company_id = $2 and facility_id = $3) h
		  left join billing.invoice_line l on l.invoice_id = h.id
		 order by l.id`, id, companyID, facilityID)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	var invoice *Invoice
	for rows.Next() {
		if invoice == nil {
			invoice = &Invoice{}
		}
		var line InvoiceLine
		if err := scanInvoiceHeader(rows, invoice,
			&line.ID, &line.Version, &line.InvoiceID, &line.ChargeID, &line.AmountMinor,
			&line.Currency); err != nil {
			return nil, postgres.MapError(err)
		}
		if line.ID != "" {
			invoice.Lines = append(invoice.Lines, line)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	if invoice == nil {
		return nil, ErrNotFound
	}
	return invoice, nil
}

// List returns at most limit invoice headers of one tenant scope ordered by
// creation time, newest first, starting after the cursor position. The caller
// reads one extra row to detect a further page.
func (r *Repository) List(ctx context.Context, q postgres.Querier, companyID, facilityID string, limit int, afterCreatedAt, afterID string) ([]Invoice, error) {
	// A nil parameter keeps the first page free of a cursor predicate without
	// casting an empty string to a timestamp.
	var after any
	if afterCreatedAt != "" {
		after = afterCreatedAt
	}
	rows, err := q.Query(ctx, `
		select `+invoiceColumns+`
		  from billing.invoice
		 where company_id = $1 and facility_id = $2
		   and ($3::timestamptz is null or (created_at, id) < ($3::timestamptz, $4))
		 order by created_at desc, id desc
		 limit $5`, companyID, facilityID, after, afterID, limit)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	invoices := make([]Invoice, 0, 16)
	for rows.Next() {
		var invoice Invoice
		if err := scanInvoiceHeader(rows, &invoice); err != nil {
			return nil, postgres.MapError(err)
		}
		invoices = append(invoices, invoice)
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	return invoices, nil
}

// Update replaces a draft invoice header and its lines when the caller's version
// is current. A zero-row update distinguishes an absent invoice, a stale
// version, and a status that no longer allows editing.
func (r *Repository) Update(ctx context.Context, q postgres.Querier, invoice *Invoice) error {
	err := q.QueryRow(ctx, `
		update billing.invoice
		   set payer_code = $2,
		       encounter_ref = nullif($3, ''),
		       currency = $4,
		       total_minor = $5,
		       version = version + 1
		 where id = $1 and company_id = $6 and facility_id = $7 and version = $8 and status = 'draft'
		returning version, created_at`,
		invoice.ID, invoice.PayerCode, invoice.EncounterRef, invoice.Currency, invoice.TotalMinor,
		invoice.CompanyID, invoice.FacilityID, invoice.Version,
	).Scan(&invoice.Version, &invoice.CreatedAt)
	if postgres.IsNoRows(err) {
		return r.explainUpdateConflict(ctx, q, invoice, StatusDraft)
	}
	if err != nil {
		return mapWriteError(err)
	}
	if _, err := q.Exec(ctx, `delete from billing.invoice_line where invoice_id = $1`, invoice.ID); err != nil {
		return mapWriteError(err)
	}
	return r.insertLines(ctx, q, invoice)
}

// Issue moves a draft invoice to issued when the caller's version is current and
// the invoice is still a draft, stamping the instant the caller supplies. A
// zero-row update distinguishes an absent invoice, a stale version, and a wrong
// status.
func (r *Repository) Issue(ctx context.Context, q postgres.Querier, invoice *Invoice, issuedAt time.Time) (int64, error) {
	var version int64
	err := q.QueryRow(ctx, `
		update billing.invoice
		   set status = 'issued',
		       issued_at = $5,
		       version = version + 1
		 where id = $1 and company_id = $2 and facility_id = $3 and version = $4 and status = 'draft'
		returning version`,
		invoice.ID, invoice.CompanyID, invoice.FacilityID, invoice.Version, issuedAt.UTC(),
	).Scan(&version)
	if postgres.IsNoRows(err) {
		return 0, r.explainUpdateConflict(ctx, q, invoice, StatusDraft)
	}
	if err != nil {
		return 0, mapWriteError(err)
	}
	return version, nil
}

// Void voids a draft or issued invoice when the caller's version is current. It
// writes no issued instant. A zero-row update distinguishes an absent invoice, a
// stale version, and a status that no longer allows voiding.
func (r *Repository) Void(ctx context.Context, q postgres.Querier, invoice *Invoice) (int64, error) {
	var version int64
	err := q.QueryRow(ctx, `
		update billing.invoice
		   set status = 'void',
		       version = version + 1
		 where id = $1 and company_id = $2 and facility_id = $3 and version = $4
		   and status in ('draft', 'issued')
		returning version`,
		invoice.ID, invoice.CompanyID, invoice.FacilityID, invoice.Version,
	).Scan(&version)
	if postgres.IsNoRows(err) {
		return 0, r.explainUpdateConflict(ctx, q, invoice, StatusDraft, StatusIssued)
	}
	if err != nil {
		return 0, mapWriteError(err)
	}
	return version, nil
}

// scanInvoiceHeader scans the shared header projection into invoice, appending
// any tail destinations such as the line columns of the aggregate read.
func scanInvoiceHeader(row rowScanner, invoice *Invoice, tail ...any) error {
	dest := []any{
		&invoice.ID, &invoice.Version, &invoice.CompanyID, &invoice.FacilityID, &invoice.EncounterRef,
		&invoice.PayerCode, &invoice.Status, &invoice.Currency, &invoice.TotalMinor, &invoice.IssuedAt,
		&invoice.CreatedAt,
	}
	dest = append(dest, tail...)
	return row.Scan(dest...)
}

// insertLines writes the invoice's replacement line set in request order.
func (r *Repository) insertLines(ctx context.Context, q postgres.Querier, invoice *Invoice) error {
	for index := range invoice.Lines {
		line := &invoice.Lines[index]
		line.InvoiceID = invoice.ID
		err := q.QueryRow(ctx, `
			insert into billing.invoice_line (id, invoice_id, charge_id, amount_minor, currency)
			values ($1, $2, $3, $4, $5)
			returning version`,
			line.ID, invoice.ID, line.ChargeID, line.AmountMinor, line.Currency,
		).Scan(&line.Version)
		if err != nil {
			return mapLineWriteError(err)
		}
	}
	return nil
}

// mapWriteError keeps a write failure inside the declared billing error set: no
// storage.* code may leave the repository. Retryable driver failures are the
// exception and must pass through untouched so postgres.TxManager.Run can retry
// them. Unique violations are collisions, and check and foreign-key violations
// mean the write was invalid.
func mapWriteError(err error) error {
	if postgres.Retryable(err) {
		return err
	}
	if postgres.IsUniqueViolation(err) {
		return ErrWriteConflict
	}
	mapped := postgres.MapError(err)
	var classified *errs.Error
	if !errors.As(mapped, &classified) || !strings.HasPrefix(classified.Code, "storage.") {
		return mapped
	}
	if classified.Kind == errs.KindInvalid {
		return ErrValidation
	}
	return ErrWriteConflict
}

// mapLineWriteError keeps a line write failure inside the declared error set.
// The only unique constraint a line insert can hit is (invoice_id, charge_id),
// so a unique violation is reported as the declared charge conflict.
func mapLineWriteError(err error) error {
	if postgres.Retryable(err) {
		return err
	}
	if postgres.IsUniqueViolation(err) {
		return ErrChargeConflict
	}
	return mapWriteError(err)
}

// explainUpdateConflict reads the row the update guard did not match. A stored
// version that differs from the caller's is a stale precondition (412) even
// when the status also forbids the mutation; 409 is for a current version whose
// status forbids it. allowed is the set of statuses the guarded update accepted.
func (r *Repository) explainUpdateConflict(ctx context.Context, q postgres.Querier, invoice *Invoice, allowed ...Status) error {
	var version int64
	var status Status
	err := q.QueryRow(ctx, `
		select version, status
		  from billing.invoice
		 where id = $1 and company_id = $2 and facility_id = $3`,
		invoice.ID, invoice.CompanyID, invoice.FacilityID,
	).Scan(&version, &status)
	if postgres.IsNoRows(err) {
		return ErrNotFound
	}
	if err != nil {
		return mapWriteError(err)
	}
	if version != invoice.Version {
		return ErrVersionConflict
	}
	for _, candidate := range allowed {
		if status == candidate {
			return ErrVersionConflict
		}
	}
	return ErrStatusConflict
}
