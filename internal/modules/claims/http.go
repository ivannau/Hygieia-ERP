package claims

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const claimRoute = "/api/v1/claims/claims"

// claimAPI is the handler-facing surface of Service, so transport tests need no
// database.
type claimAPI interface {
	Create(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, input Input) (*Claim, error)
	Get(ctx context.Context, scope contracts.TenantScope, id string) (*Claim, error)
	List(ctx context.Context, scope contracts.TenantScope, limit int, afterCreatedAt, afterID string) ([]Claim, error)
	Update(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, input Input) (*Claim, error)
	Submit(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, payerRef string) (int64, error)
	Decide(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, decision Decision, approvedMinor *int64, payerRef string) (int64, error)
	Void(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64) (int64, error)
	GetDiagnoses(ctx context.Context, scope contracts.TenantScope, id string) (*DiagnosisSet, error)
	ReplaceDiagnoses(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, input []DiagnosisInput) (*DiagnosisSet, error)
}

type claimPayload struct {
	PatientPartyID string        `json:"patient_party_id"`
	PayerCode      string        `json:"payer_code"`
	PayerMemberRef string        `json:"payer_member_ref"`
	ServiceStart   string        `json:"service_start"`
	ServiceEnd     string        `json:"service_end"`
	Currency       string        `json:"currency"`
	Lines          []linePayload `json:"lines"`
}

type linePayload struct {
	CodeSystem  string `json:"code_system"`
	Code        string `json:"code"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	SourceRef   string `json:"source_ref"`
}

type diagnosisPayload struct {
	System  string `json:"system"`
	Code    string `json:"code"`
	Primary bool   `json:"primary"`
}

type diagnosisSetPayload struct {
	Diagnoses []diagnosisPayload `json:"diagnoses"`
}

// submitPayload carries the optional payer reference a submission may record.
type submitPayload struct {
	PayerClaimRef string `json:"payer_claim_ref"`
}

// decisionPayload carries the payer's adjudication. A nil approved_minor
// distinguishes an absent amount from an explicit zero.
type decisionPayload struct {
	Decision      string `json:"decision"`
	ApprovedMinor *int64 `json:"approved_minor"`
	PayerClaimRef string `json:"payer_claim_ref"`
}

// voidPayload accepts an empty object; void carries no request members.
type voidPayload struct{}

type claimSummaryBody struct {
	ID             string     `json:"id"`
	Version        int64      `json:"version"`
	CompanyID      string     `json:"company_id"`
	FacilityID     string     `json:"facility_id"`
	PatientPartyID string     `json:"patient_party_id"`
	PayerCode      string     `json:"payer_code"`
	PayerMemberRef string     `json:"payer_member_ref"`
	ServiceStart   string     `json:"service_start"`
	ServiceEnd     string     `json:"service_end"`
	Currency       string     `json:"currency"`
	ClaimedMinor   int64      `json:"claimed_minor"`
	ApprovedMinor  *int64     `json:"approved_minor"`
	Status         Status     `json:"status"`
	PayerClaimRef  string     `json:"payer_claim_ref"`
	SubmittedAt    *time.Time `json:"submitted_at"`
	DecidedAt      *time.Time `json:"decided_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type claimLineBody struct {
	ID          string `json:"id"`
	LineNo      int    `json:"line_no"`
	CodeSystem  string `json:"code_system"`
	Code        string `json:"code"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	SourceRef   string `json:"source_ref"`
}

type claimBody struct {
	claimSummaryBody
	Lines []claimLineBody `json:"lines"`
}

type diagnosisSetBody struct {
	ClaimID   string          `json:"claim_id"`
	Version   int64           `json:"version"`
	Diagnoses []diagnosisBody `json:"diagnoses"`
}

type diagnosisBody struct {
	Sequence int    `json:"sequence"`
	System   string `json:"system"`
	Code     string `json:"code"`
	Primary  bool   `json:"primary"`
}

func toClaimInput(payload claimPayload) Input {
	lines := make([]LineInput, 0, len(payload.Lines))
	for _, line := range payload.Lines {
		lines = append(lines, LineInput{
			CodeSystem:  line.CodeSystem,
			Code:        line.Code,
			AmountMinor: line.AmountMinor,
			Currency:    line.Currency,
			SourceRef:   line.SourceRef,
		})
	}
	return Input{
		PatientPartyID: payload.PatientPartyID,
		PayerCode:      payload.PayerCode,
		PayerMemberRef: payload.PayerMemberRef,
		ServiceStart:   payload.ServiceStart,
		ServiceEnd:     payload.ServiceEnd,
		Currency:       payload.Currency,
		Lines:          lines,
	}
}

func toClaimSummary(claim *Claim) claimSummaryBody {
	return claimSummaryBody{
		ID:             claim.ID,
		Version:        claim.Version,
		CompanyID:      claim.CompanyID,
		FacilityID:     claim.FacilityID,
		PatientPartyID: claim.PatientPartyID,
		PayerCode:      claim.PayerCode,
		PayerMemberRef: claim.PayerMemberRef,
		ServiceStart:   claim.ServiceStart.String(),
		ServiceEnd:     claim.ServiceEnd.String(),
		Currency:       claim.Currency,
		ClaimedMinor:   claim.ClaimedMinor,
		ApprovedMinor:  claim.ApprovedMinor,
		Status:         claim.Status,
		PayerClaimRef:  claim.PayerClaimRef,
		SubmittedAt:    utcTime(claim.SubmittedAt),
		DecidedAt:      utcTime(claim.DecidedAt),
		CreatedAt:      claim.CreatedAt.UTC(),
		UpdatedAt:      claim.UpdatedAt.UTC(),
	}
}

func toClaimBody(claim *Claim) claimBody {
	lines := make([]claimLineBody, 0, len(claim.Lines))
	for _, line := range claim.Lines {
		lines = append(lines, claimLineBody{
			ID:          line.ID,
			LineNo:      line.LineNo,
			CodeSystem:  line.CodeSystem,
			Code:        line.Code,
			AmountMinor: line.AmountMinor,
			Currency:    line.Currency,
			SourceRef:   line.SourceRef,
		})
	}
	return claimBody{claimSummaryBody: toClaimSummary(claim), Lines: lines}
}

// toDiagnosisInputs keeps only the caller-controlled diagnosis fields.
func toDiagnosisInputs(payload diagnosisSetPayload) []DiagnosisInput {
	inputs := make([]DiagnosisInput, 0, len(payload.Diagnoses))
	for _, diagnosis := range payload.Diagnoses {
		inputs = append(inputs, DiagnosisInput{
			System:  diagnosis.System,
			Code:    diagnosis.Code,
			Primary: diagnosis.Primary,
		})
	}
	return inputs
}

// toDiagnosisSetBody renders the public diagnosis resource: the claim version
// and the ordered codes, never the stored row identities or timestamps.
func toDiagnosisSetBody(set *DiagnosisSet) diagnosisSetBody {
	diagnoses := make([]diagnosisBody, 0, len(set.Diagnoses))
	for _, diagnosis := range set.Diagnoses {
		diagnoses = append(diagnoses, diagnosisBody{
			Sequence: diagnosis.Sequence,
			System:   diagnosis.System,
			Code:     diagnosis.Code,
			Primary:  diagnosis.Primary,
		})
	}
	return diagnosisSetBody{ClaimID: set.ClaimID, Version: set.Version, Diagnoses: diagnoses}
}

// utcTime normalises an optional instant so the response offset is stable.
func utcTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	normalised := value.UTC()
	return &normalised
}

// scopeOf reads the tenant scope the platform established for this request.
func scopeOf(r *http.Request) (contracts.TenantScope, bool, error) {
	scope, err := tenancy.Require(r.Context())
	if err != nil {
		return contracts.TenantScope{}, false, err
	}
	return scope, true, nil
}

func claimRoutes(api claimAPI, shell *httpapi.Shell) []contracts.Route {
	return []contracts.Route{
		{Method: http.MethodGet, Pattern: claimRoute, Permission: "claims.claim.read", Handler: handleListClaims(api)},
		{Method: http.MethodPost, Pattern: claimRoute, Permission: "claims.claim.write", Idempotency: contracts.IdempotencyMoney, Handler: handleCreateClaim(api, shell)},
		{Method: http.MethodGet, Pattern: claimRoute + "/{id}", Permission: "claims.claim.read", Handler: handleGetClaim(api)},
		{Method: http.MethodPut, Pattern: claimRoute + "/{id}", Permission: "claims.claim.write", Handler: handleUpdateClaim(api, shell)},
		{Method: http.MethodPost, Pattern: claimRoute + "/{id}/submit", Permission: "claims.claim.write", Idempotency: contracts.IdempotencyMoney, Handler: handleSubmitClaim(api, shell)},
		{Method: http.MethodPost, Pattern: claimRoute + "/{id}/decision", Permission: "claims.claim.write", Idempotency: contracts.IdempotencyMoney, Handler: handleDecideClaim(api, shell)},
		{Method: http.MethodPost, Pattern: claimRoute + "/{id}/void", Permission: "claims.claim.write", Idempotency: contracts.IdempotencyMoney, Handler: handleVoidClaim(api, shell)},
		{Method: http.MethodGet, Pattern: claimRoute + "/{id}/diagnoses", Permission: "claims.diagnosis.read", Handler: handleGetClaimDiagnoses(api)},
		{Method: http.MethodPut, Pattern: claimRoute + "/{id}/diagnoses", Permission: "claims.diagnosis.write", Handler: handleReplaceClaimDiagnoses(api, shell)},
	}
}

func handleListClaims(api claimAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		limit, err := httpapi.ParseLimit(r)
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		var afterCreatedAt, afterID string
		if raw := r.URL.Query().Get("cursor"); raw != "" {
			afterCreatedAt, afterID, err = httpapi.DecodeCursor(claimRoute, raw)
			if err == nil {
				_, err = time.Parse(time.RFC3339Nano, afterCreatedAt)
			}
			if err != nil {
				httpapi.WriteProblemStatus(w, r, http.StatusBadRequest, "http.cursor_invalid", "The cursor is not valid for this collection.")
				return
			}
		}
		values, err := api.List(r.Context(), scope, limit+1, afterCreatedAt, afterID)
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		var next *string
		if len(values) > limit {
			values = values[:limit]
			last := values[len(values)-1]
			cursor := httpapi.EncodeCursor(claimRoute, last.CreatedAt.UTC().Format(time.RFC3339Nano), last.ID)
			next = &cursor
		}
		items := make([]claimSummaryBody, 0, len(values))
		for index := range values {
			items = append(items, toClaimSummary(&values[index]))
		}
		httpapi.WriteCollection(w, r, items, next)
	})
}

func handleCreateClaim(api claimAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			var payload claimPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			created, err := api.Create(ctx, q, scope, toClaimInput(payload))
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{
				Status:   http.StatusCreated,
				Version:  created.Version,
				Location: claimRoute + "/" + created.ID,
			}, nil
		})
	})
}

func handleGetClaim(api claimAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		claim, err := api.Get(r.Context(), scope, r.PathValue("id"))
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		httpapi.WriteResource(w, r, http.StatusOK, toClaimBody(claim), claim.Version)
	})
}

func handleUpdateClaim(api claimAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		version, err := httpapi.IfMatchVersion(r)
		if errors.Is(err, httpapi.ErrPreconditionRequired) {
			httpapi.WriteProblemStatus(w, r, http.StatusPreconditionRequired, "http.precondition_required", "If-Match is required for this request.")
			return
		}
		if err != nil {
			httpapi.WriteProblemStatus(w, r, http.StatusBadRequest, "http.precondition_invalid", "If-Match must carry a row version.")
			return
		}
		id := r.PathValue("id")
		shell.Run(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			var payload claimPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			updated, err := api.Update(ctx, q, scope, id, version, toClaimInput(payload))
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusOK, Body: toClaimBody(updated), Version: updated.Version}, nil
		})
	})
}

// ifMatchVersion maps the shell precondition failures onto their transport
// statuses. A transition parses If-Match inside the idempotent command, so the
// idempotency-key and replay checks still run first.
func ifMatchVersion(r *http.Request) (int64, error) {
	version, err := httpapi.IfMatchVersion(r)
	if errors.Is(err, httpapi.ErrPreconditionRequired) {
		return 0, &httpapi.TransportError{Status: http.StatusPreconditionRequired, Code: "http.precondition_required", Detail: "If-Match is required for this request."}
	}
	if err != nil {
		return 0, &httpapi.TransportError{Status: http.StatusBadRequest, Code: "http.precondition_invalid", Detail: "If-Match must carry a row version."}
	}
	return version, nil
}

// decodeOptionalBody parses a transition body when one was sent; submit and void
// accept an empty body.
func decodeOptionalBody(body []byte, target any) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	return httpapi.DecodeBody(body, target)
}

func handleSubmitClaim(api claimAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		id := r.PathValue("id")
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			version, err := ifMatchVersion(r)
			if err != nil {
				return httpapi.Result{}, err
			}
			var payload submitPayload
			if err := decodeOptionalBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			submitted, err := api.Submit(ctx, q, scope, id, version, payload.PayerClaimRef)
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusOK, Version: submitted}, nil
		})
	})
}

func handleDecideClaim(api claimAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		id := r.PathValue("id")
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			version, err := ifMatchVersion(r)
			if err != nil {
				return httpapi.Result{}, err
			}
			var payload decisionPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			decided, err := api.Decide(ctx, q, scope, id, version, Decision(payload.Decision), payload.ApprovedMinor, payload.PayerClaimRef)
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusOK, Version: decided}, nil
		})
	})
}

func handleVoidClaim(api claimAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		id := r.PathValue("id")
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			version, err := ifMatchVersion(r)
			if err != nil {
				return httpapi.Result{}, err
			}
			var payload voidPayload
			if err := decodeOptionalBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			voided, err := api.Void(ctx, q, scope, id, version)
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusNoContent, Version: voided}, nil
		})
	})
}

func handleGetClaimDiagnoses(api claimAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		set, err := api.GetDiagnoses(r.Context(), scope, r.PathValue("id"))
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		httpapi.WriteResource(w, r, http.StatusOK, toDiagnosisSetBody(set), set.Version)
	})
}

func handleReplaceClaimDiagnoses(api claimAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		version, err := httpapi.IfMatchVersion(r)
		if errors.Is(err, httpapi.ErrPreconditionRequired) {
			httpapi.WriteProblemStatus(w, r, http.StatusPreconditionRequired, "http.precondition_required", "If-Match is required for this request.")
			return
		}
		if err != nil {
			httpapi.WriteProblemStatus(w, r, http.StatusBadRequest, "http.precondition_invalid", "If-Match must carry a row version.")
			return
		}
		id := r.PathValue("id")
		shell.Run(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			var payload diagnosisSetPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			set, err := api.ReplaceDiagnoses(ctx, q, scope, id, version, toDiagnosisInputs(payload))
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusOK, Body: toDiagnosisSetBody(set), Version: set.Version}, nil
		})
	})
}
