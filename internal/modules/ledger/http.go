package ledger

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

const (
	accountRoute = "/api/v1/ledger/accounts"
	periodRoute  = "/api/v1/ledger/fiscal-periods"
	journalRoute = "/api/v1/ledger/journals"
)

// journalVersion is the constant entity tag a journal carries. Journals are
// append-only and immutable, so a posted representation never changes and the
// API version is the only version a client can compare.
const journalVersion int64 = 1

// ledgerAPI is the handler-facing surface of Service, so transport tests need no
// database.
type ledgerAPI interface {
	CreateAccount(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, input AccountInput) (*Account, error)
	GetAccount(ctx context.Context, scope contracts.TenantScope, id string) (*Account, error)
	ListAccounts(ctx context.Context, scope contracts.TenantScope, limit int, afterCode, afterID string) ([]Account, error)
	OpenFiscalPeriod(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, period string) (*FiscalPeriod, error)
	GetFiscalPeriod(ctx context.Context, scope contracts.TenantScope, period string) (*FiscalPeriod, error)
	ListFiscalPeriods(ctx context.Context, scope contracts.TenantScope, limit int, afterPeriod string) ([]FiscalPeriod, error)
	CloseFiscalPeriod(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, period string, version int64) (int64, error)
	PostJournal(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, input JournalInput) (*Journal, error)
	GetJournal(ctx context.Context, scope contracts.TenantScope, id string) (*Journal, error)
	ListJournals(ctx context.Context, scope contracts.TenantScope, limit int, afterPostedAt, afterID string) ([]Journal, error)
}

type accountPayload struct {
	Code string      `json:"code"`
	Name string      `json:"name"`
	Kind AccountKind `json:"kind"`
}

type periodPayload struct {
	Period string `json:"period"`
}

type journalLinePayload struct {
	AccountID   string `json:"account_id"`
	DebitMinor  int64  `json:"debit_minor"`
	CreditMinor int64  `json:"credit_minor"`
	Currency    string `json:"currency"`
}

type journalPayload struct {
	Period   string               `json:"period"`
	Source   string               `json:"source"`
	SourceID string               `json:"source_id"`
	Lines    []journalLinePayload `json:"lines"`
}

type accountBody struct {
	ID        string      `json:"id"`
	Version   int64       `json:"version"`
	CompanyID string      `json:"company_id"`
	Code      string      `json:"code"`
	Name      string      `json:"name"`
	Kind      AccountKind `json:"kind"`
	CreatedAt time.Time   `json:"created_at"`
}

type periodBody struct {
	CompanyID string             `json:"company_id"`
	Period    string             `json:"period"`
	Status    FiscalPeriodStatus `json:"status"`
	Version   int64              `json:"version"`
	ClosedAt  *time.Time         `json:"closed_at"`
}

type journalSummaryBody struct {
	ID         string    `json:"id"`
	CompanyID  string    `json:"company_id"`
	FacilityID string    `json:"facility_id"`
	Period     string    `json:"period"`
	Source     string    `json:"source"`
	SourceID   string    `json:"source_id"`
	PostedAt   time.Time `json:"posted_at"`
}

type journalLineBody struct {
	ID          string `json:"id"`
	AccountID   string `json:"account_id"`
	DebitMinor  int64  `json:"debit_minor"`
	CreditMinor int64  `json:"credit_minor"`
	Currency    string `json:"currency"`
}

type journalBody struct {
	journalSummaryBody
	Lines []journalLineBody `json:"lines"`
}

func toAccountInput(payload accountPayload) AccountInput {
	return AccountInput{Code: payload.Code, Name: payload.Name, Kind: payload.Kind}
}

func toAccountBody(account *Account) accountBody {
	return accountBody{
		ID:        account.ID,
		Version:   account.Version,
		CompanyID: account.CompanyID,
		Code:      account.Code,
		Name:      account.Name,
		Kind:      account.Kind,
		CreatedAt: account.CreatedAt.UTC(),
	}
}

func toPeriodBody(period *FiscalPeriod) periodBody {
	var closedAt *time.Time
	if period.ClosedAt != nil {
		normalised := period.ClosedAt.UTC()
		closedAt = &normalised
	}
	return periodBody{
		CompanyID: period.CompanyID,
		Period:    period.Period,
		Status:    period.Status,
		Version:   period.Version,
		ClosedAt:  closedAt,
	}
}

func toJournalInput(payload journalPayload) JournalInput {
	lines := make([]JournalLineInput, 0, len(payload.Lines))
	for _, line := range payload.Lines {
		lines = append(lines, JournalLineInput{
			AccountID:   line.AccountID,
			DebitMinor:  line.DebitMinor,
			CreditMinor: line.CreditMinor,
			Currency:    line.Currency,
		})
	}
	return JournalInput{Period: payload.Period, Source: payload.Source, SourceID: payload.SourceID, Lines: lines}
}

func toJournalSummary(journal *Journal) journalSummaryBody {
	return journalSummaryBody{
		ID:         journal.ID,
		CompanyID:  journal.CompanyID,
		FacilityID: journal.FacilityID,
		Period:     journal.Period,
		Source:     journal.Source,
		SourceID:   journal.SourceID,
		PostedAt:   journal.PostedAt.UTC(),
	}
}

func toJournalBody(journal *Journal) journalBody {
	lines := make([]journalLineBody, 0, len(journal.Lines))
	for _, line := range journal.Lines {
		lines = append(lines, journalLineBody{
			ID:          line.ID,
			AccountID:   line.AccountID,
			DebitMinor:  line.DebitMinor,
			CreditMinor: line.CreditMinor,
			Currency:    line.Currency,
		})
	}
	return journalBody{journalSummaryBody: toJournalSummary(journal), Lines: lines}
}

// scopeOf reads the tenant scope the platform established for this request.
func scopeOf(r *http.Request) (contracts.TenantScope, bool, error) {
	scope, err := tenancy.Require(r.Context())
	if err != nil {
		return contracts.TenantScope{}, false, err
	}
	return scope, true, nil
}

func ledgerRoutes(api ledgerAPI, shell *httpapi.Shell) []contracts.Route {
	return []contracts.Route{
		{Method: http.MethodPost, Pattern: accountRoute, Permission: "ledger.account.write", Idempotency: contracts.IdempotencyMoney, Handler: handleCreateAccount(api, shell)},
		{Method: http.MethodGet, Pattern: accountRoute, Permission: "ledger.account.read", Handler: handleListAccounts(api)},
		{Method: http.MethodGet, Pattern: accountRoute + "/{id}", Permission: "ledger.account.read", Handler: handleGetAccount(api)},
		{Method: http.MethodPost, Pattern: periodRoute, Permission: "ledger.period.close", Idempotency: contracts.IdempotencyMoney, Handler: handleOpenPeriod(api, shell)},
		{Method: http.MethodGet, Pattern: periodRoute, Permission: "ledger.period.read", Handler: handleListPeriods(api)},
		{Method: http.MethodGet, Pattern: periodRoute + "/{period}", Permission: "ledger.period.read", Handler: handleGetPeriod(api)},
		{Method: http.MethodPost, Pattern: periodRoute + "/{period}/close", Permission: "ledger.period.close", Idempotency: contracts.IdempotencyMoney, Handler: handleClosePeriod(api, shell)},
		{Method: http.MethodPost, Pattern: journalRoute, Permission: "ledger.journal.post", Idempotency: contracts.IdempotencyMoney, Handler: handlePostJournal(api, shell)},
		{Method: http.MethodGet, Pattern: journalRoute, Permission: "ledger.journal.read", Handler: handleListJournals(api)},
		{Method: http.MethodGet, Pattern: journalRoute + "/{id}", Permission: "ledger.journal.read", Handler: handleGetJournal(api)},
	}
}

func handleCreateAccount(api ledgerAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			var payload accountPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			account, err := api.CreateAccount(ctx, q, scope, toAccountInput(payload))
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{
				Status:   http.StatusCreated,
				Version:  account.Version,
				Location: accountRoute + "/" + account.ID,
			}, nil
		})
	})
}

func handleListAccounts(api ledgerAPI) http.Handler {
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
		var afterCode, afterID string
		if raw := r.URL.Query().Get("cursor"); raw != "" {
			afterCode, afterID, err = httpapi.DecodeCursor(accountRoute, raw)
			if err != nil {
				httpapi.WriteProblemStatus(w, r, http.StatusBadRequest, "http.cursor_invalid", "The cursor is not valid for this collection.")
				return
			}
		}
		accounts, err := api.ListAccounts(r.Context(), scope, limit+1, afterCode, afterID)
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		var next *string
		if len(accounts) > limit {
			accounts = accounts[:limit]
			last := accounts[len(accounts)-1]
			cursor := httpapi.EncodeCursor(accountRoute, last.Code, last.ID)
			next = &cursor
		}
		items := make([]accountBody, 0, len(accounts))
		for index := range accounts {
			items = append(items, toAccountBody(&accounts[index]))
		}
		httpapi.WriteCollection(w, r, items, next)
	})
}

func handleGetAccount(api ledgerAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		account, err := api.GetAccount(r.Context(), scope, r.PathValue("id"))
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		httpapi.WriteResource(w, r, http.StatusOK, toAccountBody(account), account.Version)
	})
}

func handleOpenPeriod(api ledgerAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			var payload periodPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			opened, err := api.OpenFiscalPeriod(ctx, q, scope, payload.Period)
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{
				Status:   http.StatusCreated,
				Version:  opened.Version,
				Location: periodRoute + "/" + opened.Period,
			}, nil
		})
	})
}

func handleListPeriods(api ledgerAPI) http.Handler {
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
		var afterPeriod string
		if raw := r.URL.Query().Get("cursor"); raw != "" {
			afterPeriod, _, err = httpapi.DecodeCursor(periodRoute, raw)
			if err != nil {
				httpapi.WriteProblemStatus(w, r, http.StatusBadRequest, "http.cursor_invalid", "The cursor is not valid for this collection.")
				return
			}
		}
		periods, err := api.ListFiscalPeriods(r.Context(), scope, limit+1, afterPeriod)
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		var next *string
		if len(periods) > limit {
			periods = periods[:limit]
			cursor := httpapi.EncodeCursor(periodRoute, periods[len(periods)-1].Period, "")
			next = &cursor
		}
		items := make([]periodBody, 0, len(periods))
		for index := range periods {
			items = append(items, toPeriodBody(&periods[index]))
		}
		httpapi.WriteCollection(w, r, items, next)
	})
}

func handleGetPeriod(api ledgerAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		period, err := api.GetFiscalPeriod(r.Context(), scope, r.PathValue("period"))
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		httpapi.WriteResource(w, r, http.StatusOK, toPeriodBody(period), period.Version)
	})
}

func handleClosePeriod(api ledgerAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		period := r.PathValue("period")
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, _ []byte) (httpapi.Result, error) {
			// The transition parses If-Match inside the idempotent command, so
			// the key and replay checks still run first.
			version, err := httpapi.IfMatchVersion(r)
			if errors.Is(err, httpapi.ErrPreconditionRequired) {
				return httpapi.Result{}, &httpapi.TransportError{Status: http.StatusPreconditionRequired, Code: "http.precondition_required", Detail: "If-Match is required for this request."}
			}
			if err != nil {
				return httpapi.Result{}, &httpapi.TransportError{Status: http.StatusBadRequest, Code: "http.precondition_invalid", Detail: "If-Match must carry a row version."}
			}
			closed, err := api.CloseFiscalPeriod(ctx, q, scope, period, version)
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusOK, Version: closed}, nil
		})
	})
}

func handlePostJournal(api ledgerAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			var payload journalPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			journal, err := api.PostJournal(ctx, q, scope, toJournalInput(payload))
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{
				Status:   http.StatusCreated,
				Version:  journalVersion,
				Location: journalRoute + "/" + journal.ID,
			}, nil
		})
	})
}

func handleListJournals(api ledgerAPI) http.Handler {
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
		var afterPostedAt, afterID string
		if raw := r.URL.Query().Get("cursor"); raw != "" {
			afterPostedAt, afterID, err = httpapi.DecodeCursor(journalRoute, raw)
			if err == nil {
				_, err = time.Parse(time.RFC3339Nano, afterPostedAt)
			}
			if err != nil {
				httpapi.WriteProblemStatus(w, r, http.StatusBadRequest, "http.cursor_invalid", "The cursor is not valid for this collection.")
				return
			}
		}
		journals, err := api.ListJournals(r.Context(), scope, limit+1, afterPostedAt, afterID)
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		var next *string
		if len(journals) > limit {
			journals = journals[:limit]
			last := journals[len(journals)-1]
			cursor := httpapi.EncodeCursor(journalRoute, last.PostedAt.UTC().Format(time.RFC3339Nano), last.ID)
			next = &cursor
		}
		items := make([]journalSummaryBody, 0, len(journals))
		for index := range journals {
			items = append(items, toJournalSummary(&journals[index]))
		}
		httpapi.WriteCollection(w, r, items, next)
	})
}

func handleGetJournal(api ledgerAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		journal, err := api.GetJournal(r.Context(), scope, r.PathValue("id"))
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		httpapi.WriteResource(w, r, http.StatusOK, toJournalBody(journal), journalVersion)
	})
}
