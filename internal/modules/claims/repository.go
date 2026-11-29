package claims

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/kit/temporal"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// claimColumns is the header projection shared by reads. Service dates are
// rendered as civil calendar days so no timezone or driver layout can shift
// them.
const claimColumns = `id, version, company_id, facility_id, patient_party_id, payer_code,
	coalesce(payer_member_ref, ''), to_char(service_start, 'YYYY-MM-DD'), to_char(service_end, 'YYYY-MM-DD'),
	currency, claimed_minor, approved_minor, status, coalesce(payer_claim_ref, ''),
	submitted_at, decided_at, created_at, updated_at`

// rowScanner is the scan surface shared by pgx.Row and pgx.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// Repository reads and writes the claims schema. It never opens a transaction;
// the caller supplies the querier so one unit of work stays one transaction.
type Repository struct{}

// NewRepository returns a repository.
func NewRepository() *Repository { return &Repository{} }

// Create inserts a draft claim header and its lines, filling their server-side
// fields.
func (r *Repository) Create(ctx context.Context, q postgres.Querier, claim *Claim) error {
	err := q.QueryRow(ctx, `
		insert into claims.claim (
			id, company_id, facility_id, patient_party_id, payer_code, payer_member_ref,
			service_start, service_end, currency, claimed_minor, status)
		values ($1, $2, $3, $4, $5, nullif($6, ''), $7::date, $8::date, $9, $10, $11)
		returning version, created_at, updated_at`,
		claim.ID, claim.CompanyID, claim.FacilityID, claim.PatientPartyID, claim.PayerCode,
		claim.PayerMemberRef, claim.ServiceStart.String(), claim.ServiceEnd.String(),
		claim.Currency, claim.ClaimedMinor, string(claim.Status),
	).Scan(&claim.Version, &claim.CreatedAt, &claim.UpdatedAt)
	if err != nil {
		return mapWriteError(err)
	}
	return r.insertLines(ctx, q, claim)
}

// Get loads one claim aggregate inside a tenant scope. The header and its lines
// are read in one statement so a concurrent line replacement cannot pair one
// version's header with another version's lines.
func (r *Repository) Get(ctx context.Context, q postgres.Querier, companyID, facilityID, id string) (*Claim, error) {
	rows, err := q.Query(ctx, `
		select h.*,
		       coalesce(l.id, ''), coalesce(l.version, 0), coalesce(l.claim_id, ''), coalesce(l.line_no, 0),
		       coalesce(l.code_system, ''), coalesce(l.code, ''), coalesce(l.amount_minor, 0),
		       coalesce(l.currency, ''), coalesce(l.source_ref, ''), coalesce(l.created_at, h.created_at)
		  from (select `+claimColumns+`
		          from claims.claim
		         where id = $1 and company_id = $2 and facility_id = $3) h
		  left join claims.claim_line l on l.claim_id = h.id
		 order by l.line_no`, id, companyID, facilityID)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	var claim *Claim
	for rows.Next() {
		if claim == nil {
			claim = &Claim{}
		}
		var line ClaimLine
		if err := scanClaimHeader(rows, claim,
			&line.ID, &line.Version, &line.ClaimID, &line.LineNo, &line.CodeSystem, &line.Code,
			&line.AmountMinor, &line.Currency, &line.SourceRef, &line.CreatedAt); err != nil {
			return nil, postgres.MapError(err)
		}
		if line.ID != "" {
			claim.Lines = append(claim.Lines, line)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	if claim == nil {
		return nil, ErrNotFound
	}
	return claim, nil
}

// GetDiagnoses loads one claim's coded diagnoses inside a tenant scope. The
// header and its diagnoses are read in one statement so a concurrent
// replacement cannot pair one version's header with another version's
// diagnoses. A claim without diagnoses still yields its identifier and version.
func (r *Repository) GetDiagnoses(ctx context.Context, q postgres.Querier, companyID, facilityID, id string) (*DiagnosisSet, error) {
	rows, err := q.Query(ctx, `
		select c.id, c.version, d.id, d.version, d.system, d.code, d.sequence,
		       d.primary_diagnosis, d.created_at
		  from claims.claim c
		  left join claims.claim_diagnosis d on d.claim_id = c.id
		 where c.id = $1 and c.company_id = $2 and c.facility_id = $3
		 order by d.sequence`, id, companyID, facilityID)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	var set *DiagnosisSet
	for rows.Next() {
		if set == nil {
			set = &DiagnosisSet{}
		}
		var (
			diagnosisID      *string
			diagnosisVersion *int64
			system           *string
			code             *string
			sequence         *int
			primary          *bool
			createdAt        *time.Time
		)
		if err := rows.Scan(&set.ClaimID, &set.Version, &diagnosisID, &diagnosisVersion,
			&system, &code, &sequence, &primary, &createdAt); err != nil {
			return nil, postgres.MapError(err)
		}
		if diagnosisID == nil {
			continue
		}
		set.Diagnoses = append(set.Diagnoses, ClaimDiagnosis{
			ID:        *diagnosisID,
			Version:   *diagnosisVersion,
			ClaimID:   set.ClaimID,
			System:    *system,
			Code:      *code,
			Sequence:  *sequence,
			Primary:   *primary,
			CreatedAt: *createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	if set == nil {
		return nil, ErrNotFound
	}
	return set, nil
}

// List returns at most limit claims of one tenant scope ordered by creation
// time, newest first, starting after the cursor position. The caller reads one
// extra row to detect a further page.
func (r *Repository) List(ctx context.Context, q postgres.Querier, companyID, facilityID string, limit int, afterCreatedAt, afterID string) ([]Claim, error) {
	// A nil parameter keeps the first page free of a cursor predicate without
	// casting an empty string to a timestamp.
	var after any
	if afterCreatedAt != "" {
		after = afterCreatedAt
	}
	rows, err := q.Query(ctx, `
		select `+claimColumns+`
		  from claims.claim
		 where company_id = $1 and facility_id = $2
		   and ($3::timestamptz is null or (created_at, id) < ($3::timestamptz, $4))
		 order by created_at desc, id desc
		 limit $5`, companyID, facilityID, after, afterID, limit)
	if err != nil {
		return nil, postgres.MapError(err)
	}
	defer rows.Close()
	claims := make([]Claim, 0, 16)
	for rows.Next() {
		claim, err := scanClaim(rows)
		if err != nil {
			return nil, postgres.MapError(err)
		}
		claims = append(claims, *claim)
	}
	if err := rows.Err(); err != nil {
		return nil, postgres.MapError(err)
	}
	return claims, nil
}

// HasPrimaryDiagnosis reports whether a claim has at least one primary coded
// diagnosis. Submission requires one; the join on the claim repeats the tenant
// predicate so a diagnosis row from another scope cannot satisfy the check.
func (r *Repository) HasPrimaryDiagnosis(ctx context.Context, q postgres.Querier, companyID, facilityID, claimID string) (bool, error) {
	var exists bool
	err := q.QueryRow(ctx, `
		select exists (
			select 1
			  from claims.claim_diagnosis d
			  join claims.claim c on c.id = d.claim_id
			 where d.claim_id = $1 and c.company_id = $2 and c.facility_id = $3
			   and d.primary_diagnosis)`, claimID, companyID, facilityID).Scan(&exists)
	if err != nil {
		return false, postgres.MapError(err)
	}
	return exists, nil
}

// Submit moves a draft claim to submitted when the caller's version is current
// and the claim is still a draft, stamping the submission instant the caller
// supplies and recording the payer reference when one was given. A zero-row
// update distinguishes an absent claim, a stale version, and a wrong status.
func (r *Repository) Submit(ctx context.Context, q postgres.Querier, claim *Claim, payerRef string, submittedAt time.Time) (int64, error) {
	var version int64
	err := q.QueryRow(ctx, `
		update claims.claim
		   set status = 'submitted',
		       submitted_at = $5,
		       payer_claim_ref = nullif($6, ''),
		       version = version + 1,
		       updated_at = now()
		 where id = $1 and company_id = $2 and facility_id = $3 and version = $4 and status = 'draft'
		returning version`,
		claim.ID, claim.CompanyID, claim.FacilityID, claim.Version, submittedAt.UTC(), payerRef,
	).Scan(&version)
	if postgres.IsNoRows(err) {
		return 0, r.explainUpdateConflict(ctx, q, claim, StatusDraft)
	}
	if err != nil {
		return 0, mapTransitionWriteError(err)
	}
	return version, nil
}

// Decide records the payer's adjudication when the caller's version is current
// and the claim is still submitted, stamping the decision instant the caller
// supplies and keeping an earlier payer reference when the decision supplies
// none. A zero-row update distinguishes an absent claim, a stale version, and a
// wrong status.
func (r *Repository) Decide(ctx context.Context, q postgres.Querier, claim *Claim, status Status, approvedMinor *int64, payerRef string, decidedAt time.Time) (int64, error) {
	var version int64
	err := q.QueryRow(ctx, `
		update claims.claim
		   set status = $5,
		       approved_minor = $6,
		       decided_at = $7,
		       payer_claim_ref = coalesce(nullif($8, ''), payer_claim_ref),
		       version = version + 1,
		       updated_at = now()
		 where id = $1 and company_id = $2 and facility_id = $3 and version = $4 and status = 'submitted'
		returning version`,
		claim.ID, claim.CompanyID, claim.FacilityID, claim.Version, string(status), approvedMinor,
		decidedAt.UTC(), payerRef,
	).Scan(&version)
	if postgres.IsNoRows(err) {
		return 0, r.explainUpdateConflict(ctx, q, claim, StatusSubmitted)
	}
	if err != nil {
		return 0, mapTransitionWriteError(err)
	}
	return version, nil
}

// Void voids a draft claim when the caller's version is current and the claim
// is still a draft. It writes no submission or decision instant. A zero-row
// update distinguishes an absent claim, a stale version, and a wrong status.
func (r *Repository) Void(ctx context.Context, q postgres.Querier, claim *Claim) (int64, error) {
	var version int64
	err := q.QueryRow(ctx, `
		update claims.claim
		   set status = 'void',
		       version = version + 1,
		       updated_at = now()
		 where id = $1 and company_id = $2 and facility_id = $3 and version = $4 and status = 'draft'
		returning version`,
		claim.ID, claim.CompanyID, claim.FacilityID, claim.Version,
	).Scan(&version)
	if postgres.IsNoRows(err) {
		return 0, r.explainUpdateConflict(ctx, q, claim, StatusDraft)
	}
	if err != nil {
		return 0, mapWriteError(err)
	}
	return version, nil
}

// Update replaces a draft claim header and its lines when the caller's version
// is current. A zero-row update distinguishes an absent claim, a stale version,
// and a status that no longer allows editing.
func (r *Repository) Update(ctx context.Context, q postgres.Querier, claim *Claim) error {
	err := q.QueryRow(ctx, `
		update claims.claim
		   set patient_party_id = $2,
		       payer_code = $3,
		       payer_member_ref = nullif($4, ''),
		       service_start = $5::date,
		       service_end = $6::date,
		       currency = $7,
		       claimed_minor = $8,
		       version = version + 1,
		       updated_at = now()
		 where id = $1 and company_id = $9 and facility_id = $10 and version = $11 and status = 'draft'
		returning version, created_at, updated_at`,
		claim.ID, claim.PatientPartyID, claim.PayerCode, claim.PayerMemberRef,
		claim.ServiceStart.String(), claim.ServiceEnd.String(), claim.Currency, claim.ClaimedMinor,
		claim.CompanyID, claim.FacilityID, claim.Version,
	).Scan(&claim.Version, &claim.CreatedAt, &claim.UpdatedAt)
	if postgres.IsNoRows(err) {
		return r.explainUpdateConflict(ctx, q, claim, StatusDraft)
	}
	if err != nil {
		return mapWriteError(err)
	}
	if _, err := q.Exec(ctx, `delete from claims.claim_line where claim_id = $1`, claim.ID); err != nil {
		return mapWriteError(err)
	}
	return r.insertLines(ctx, q, claim)
}

// ReplaceDiagnoses replaces a draft claim's coded diagnoses when the caller's
// version is current. The guarded header update bumps the claim version, so the
// same entity tag protects the header, its lines, and its diagnoses; the
// replacement rows carry the server identifiers and one-based order the service
// assigned. A zero-row update distinguishes an absent claim, a stale version,
// and a status that no longer allows editing.
func (r *Repository) ReplaceDiagnoses(ctx context.Context, q postgres.Querier, claim *Claim, diagnoses []ClaimDiagnosis) (int64, error) {
	var version int64
	err := q.QueryRow(ctx, `
		update claims.claim
		   set version = version + 1,
		       updated_at = now()
		 where id = $1 and company_id = $2 and facility_id = $3 and version = $4 and status = 'draft'
		returning version`,
		claim.ID, claim.CompanyID, claim.FacilityID, claim.Version,
	).Scan(&version)
	if postgres.IsNoRows(err) {
		return 0, r.explainUpdateConflict(ctx, q, claim, StatusDraft)
	}
	if err != nil {
		return 0, mapWriteError(err)
	}
	if _, err := q.Exec(ctx, `delete from claims.claim_diagnosis where claim_id = $1`, claim.ID); err != nil {
		return 0, mapWriteError(err)
	}
	for index := range diagnoses {
		diagnosis := &diagnoses[index]
		diagnosis.ClaimID = claim.ID
		err := q.QueryRow(ctx, `
			insert into claims.claim_diagnosis (
				id, claim_id, system, code, sequence, primary_diagnosis)
			values ($1, $2, $3, $4, $5, $6)
			returning version, created_at`,
			diagnosis.ID, claim.ID, diagnosis.System, diagnosis.Code, diagnosis.Sequence,
			diagnosis.Primary,
		).Scan(&diagnosis.Version, &diagnosis.CreatedAt)
		if err != nil {
			return 0, mapWriteError(err)
		}
	}
	return version, nil
}

// scanClaim reads one header row and parses its civil service dates.
func scanClaim(row rowScanner) (*Claim, error) {
	claim := &Claim{}
	if err := scanClaimHeader(row, claim); err != nil {
		return nil, err
	}
	return claim, nil
}

// scanClaimHeader scans the shared header projection into claim, appending any
// tail destinations such as the line columns of the aggregate read.
func scanClaimHeader(row rowScanner, claim *Claim, tail ...any) error {
	var serviceStart, serviceEnd string
	dest := []any{
		&claim.ID, &claim.Version, &claim.CompanyID, &claim.FacilityID, &claim.PatientPartyID, &claim.PayerCode,
		&claim.PayerMemberRef, &serviceStart, &serviceEnd, &claim.Currency, &claim.ClaimedMinor,
		&claim.ApprovedMinor, &claim.Status, &claim.PayerClaimRef, &claim.SubmittedAt, &claim.DecidedAt,
		&claim.CreatedAt, &claim.UpdatedAt,
	}
	dest = append(dest, tail...)
	if err := row.Scan(dest...); err != nil {
		return err
	}
	var err error
	if claim.ServiceStart, err = temporal.ParseDate(serviceStart); err != nil {
		return err
	}
	if claim.ServiceEnd, err = temporal.ParseDate(serviceEnd); err != nil {
		return err
	}
	return nil
}

// insertLines writes the claim's replacement line set in request order.
func (r *Repository) insertLines(ctx context.Context, q postgres.Querier, claim *Claim) error {
	for index := range claim.Lines {
		line := &claim.Lines[index]
		line.ClaimID = claim.ID
		err := q.QueryRow(ctx, `
			insert into claims.claim_line (
				id, claim_id, line_no, code_system, code, amount_minor, currency, source_ref)
			values ($1, $2, $3, $4, $5, $6, $7, nullif($8, ''))
			returning version, created_at`,
			line.ID, claim.ID, line.LineNo, line.CodeSystem, line.Code, line.AmountMinor,
			line.Currency, line.SourceRef,
		).Scan(&line.Version, &line.CreatedAt)
		if err != nil {
			return mapWriteError(err)
		}
	}
	return nil
}

// mapWriteError keeps a write failure inside the declared claim error set: no
// storage.* code may leave the repository. Retryable driver failures are the
// exception and must pass through untouched so postgres.TxManager.Run can
// retry them. Unique violations are collisions, check and foreign-key
// violations mean the write was invalid, and an unavailable adapter is
// retryable later.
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
	switch classified.Kind {
	case errs.KindInvalid:
		return ErrValidation
	case errs.KindConflict:
		return ErrWriteConflict
	case errs.KindUnavailable:
		return ErrUnavailable
	default:
		return ErrWriteConflict
	}
}

// mapTransitionWriteError keeps a lifecycle transition failure inside the
// declared error set. The only unique constraint a transition can collide with
// is the payer-reference index, so a unique violation is reported as a payer
// reference conflict; every other failure follows the shared write mapping,
// including retryable serialization failures and deadlocks.
func mapTransitionWriteError(err error) error {
	if postgres.IsUniqueViolation(err) {
		return ErrPayerReferenceConflict
	}
	return mapWriteError(err)
}

// explainUpdateConflict reads the row the update guard did not match. A stored
// version that differs from the caller's is a stale precondition (412) even
// when the status also forbids the mutation; 409 is for a current version whose
// status forbids it. allowed is the status the guarded update required.
func (r *Repository) explainUpdateConflict(ctx context.Context, q postgres.Querier, claim *Claim, allowed Status) error {
	var version int64
	var status Status
	err := q.QueryRow(ctx, `
		select version, status
		  from claims.claim
		 where id = $1 and company_id = $2 and facility_id = $3`,
		claim.ID, claim.CompanyID, claim.FacilityID,
	).Scan(&version, &status)
	if postgres.IsNoRows(err) {
		return ErrNotFound
	}
	if err != nil {
		return mapWriteError(err)
	}
	if version != claim.Version {
		return ErrVersionConflict
	}
	if status != allowed {
		return ErrStatusConflict
	}
	// The guarded update matched no row but the stored row still looks current:
	// report an optimistic conflict rather than inventing a different failure.
	return ErrVersionConflict
}
