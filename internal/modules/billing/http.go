package billing

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const invoiceRoute = "/api/v1/billing/invoices"

// invoiceAPI is the handler-facing surface of Service, so transport tests need
// no database.
type invoiceAPI interface {
	Create(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, input Input) (*Invoice, error)
	Get(ctx context.Context, scope contracts.TenantScope, id string) (*Invoice, error)
	List(ctx context.Context, scope contracts.TenantScope, limit int, afterCreatedAt, afterID string) ([]Invoice, error)
	Update(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, input Input) (*Invoice, error)
	Issue(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64) (int64, error)
	Void(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64) (int64, error)
}

type invoicePayload struct {
	PayerCode    string               `json:"payer_code"`
	EncounterRef string               `json:"encounter_ref"`
	Currency     string               `json:"currency"`
	Lines        []invoiceLinePayload `json:"lines"`
}

type invoiceLinePayload struct {
	ChargeID    string `json:"charge_id"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

type invoiceSummaryBody struct {
	ID           string     `json:"id"`
	Version      int64      `json:"version"`
	CompanyID    string     `json:"company_id"`
	FacilityID   string     `json:"facility_id"`
	EncounterRef string     `json:"encounter_ref"`
	PayerCode    string     `json:"payer_code"`
	Status       Status     `json:"status"`
	Currency     string     `json:"currency"`
	TotalMinor   int64      `json:"total_minor"`
	IssuedAt     *time.Time `json:"issued_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

type invoiceLineBody struct {
	ID          string `json:"id"`
	ChargeID    string `json:"charge_id"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

type invoiceBody struct {
	invoiceSummaryBody
	Lines []invoiceLineBody `json:"lines"`
}

func toInvoiceInput(payload invoicePayload) Input {
	lines := make([]LineInput, 0, len(payload.Lines))
	for _, line := range payload.Lines {
		lines = append(lines, LineInput{
			ChargeID:    line.ChargeID,
			AmountMinor: line.AmountMinor,
			Currency:    line.Currency,
		})
	}
	return Input{
		PayerCode:    payload.PayerCode,
		EncounterRef: payload.EncounterRef,
		Currency:     payload.Currency,
		Lines:        lines,
	}
}

func toInvoiceSummary(invoice *Invoice) invoiceSummaryBody {
	return invoiceSummaryBody{
		ID:           invoice.ID,
		Version:      invoice.Version,
		CompanyID:    invoice.CompanyID,
		FacilityID:   invoice.FacilityID,
		EncounterRef: invoice.EncounterRef,
		PayerCode:    invoice.PayerCode,
		Status:       invoice.Status,
		Currency:     invoice.Currency,
		TotalMinor:   invoice.TotalMinor,
		IssuedAt:     utcTime(invoice.IssuedAt),
		CreatedAt:    invoice.CreatedAt.UTC(),
	}
}

func toInvoiceBody(invoice *Invoice) invoiceBody {
	lines := make([]invoiceLineBody, 0, len(invoice.Lines))
	for _, line := range invoice.Lines {
		lines = append(lines, invoiceLineBody{
			ID:          line.ID,
			ChargeID:    line.ChargeID,
			AmountMinor: line.AmountMinor,
			Currency:    line.Currency,
		})
	}
	return invoiceBody{invoiceSummaryBody: toInvoiceSummary(invoice), Lines: lines}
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

func invoiceRoutes(api invoiceAPI, shell *httpapi.Shell) []contracts.Route {
	return []contracts.Route{
		{Method: http.MethodGet, Pattern: invoiceRoute, Permission: "billing.invoice.read", Handler: handleListInvoices(api)},
		{Method: http.MethodPost, Pattern: invoiceRoute, Permission: "billing.invoice.write", Idempotency: contracts.IdempotencyMoney, Handler: handleCreateInvoice(api, shell)},
		{Method: http.MethodGet, Pattern: invoiceRoute + "/{id}", Permission: "billing.invoice.read", Handler: handleGetInvoice(api)},
		{Method: http.MethodPut, Pattern: invoiceRoute + "/{id}", Permission: "billing.invoice.write", Handler: handleUpdateInvoice(api, shell)},
		{Method: http.MethodPost, Pattern: invoiceRoute + "/{id}/issue", Permission: "billing.invoice.issue", Idempotency: contracts.IdempotencyMoney, Handler: handleIssueInvoice(api, shell)},
		{Method: http.MethodPost, Pattern: invoiceRoute + "/{id}/void", Permission: "billing.invoice.write", Idempotency: contracts.IdempotencyMoney, Handler: handleVoidInvoice(api, shell)},
	}
}

func handleListInvoices(api invoiceAPI) http.Handler {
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
			afterCreatedAt, afterID, err = httpapi.DecodeCursor(invoiceRoute, raw)
			if err == nil {
				_, err = time.Parse(time.RFC3339Nano, afterCreatedAt)
			}
			if err != nil {
				httpapi.WriteProblemStatus(w, r, http.StatusBadRequest, "http.cursor_invalid", "The cursor is not valid for this collection.")
				return
			}
		}
		invoices, err := api.List(r.Context(), scope, limit+1, afterCreatedAt, afterID)
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		var next *string
		if len(invoices) > limit {
			invoices = invoices[:limit]
			last := invoices[len(invoices)-1]
			cursor := httpapi.EncodeCursor(invoiceRoute, last.CreatedAt.UTC().Format(time.RFC3339Nano), last.ID)
			next = &cursor
		}
		items := make([]invoiceSummaryBody, 0, len(invoices))
		for index := range invoices {
			items = append(items, toInvoiceSummary(&invoices[index]))
		}
		httpapi.WriteCollection(w, r, items, next)
	})
}

func handleCreateInvoice(api invoiceAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			var payload invoicePayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			created, err := api.Create(ctx, q, scope, toInvoiceInput(payload))
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{
				Status:   http.StatusCreated,
				Version:  created.Version,
				Location: invoiceRoute + "/" + created.ID,
			}, nil
		})
	})
}

func handleGetInvoice(api invoiceAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		invoice, err := api.Get(r.Context(), scope, r.PathValue("id"))
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		httpapi.WriteResource(w, r, http.StatusOK, toInvoiceBody(invoice), invoice.Version)
	})
}

func handleUpdateInvoice(api invoiceAPI, shell *httpapi.Shell) http.Handler {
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
			var payload invoicePayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			updated, err := api.Update(ctx, q, scope, id, version, toInvoiceInput(payload))
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusOK, Body: toInvoiceBody(updated), Version: updated.Version}, nil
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

func handleIssueInvoice(api invoiceAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		id := r.PathValue("id")
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, _ []byte) (httpapi.Result, error) {
			version, err := ifMatchVersion(r)
			if err != nil {
				return httpapi.Result{}, err
			}
			issued, err := api.Issue(ctx, q, scope, id, version)
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusOK, Version: issued}, nil
		})
	})
}

func handleVoidInvoice(api invoiceAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		id := r.PathValue("id")
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, _ []byte) (httpapi.Result, error) {
			version, err := ifMatchVersion(r)
			if err != nil {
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
