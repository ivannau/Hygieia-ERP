package org

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const companyRoute = "/api/v1/org/companies"

// companyAPI is the handler-facing surface of Service, so transport tests need
// no database.
type companyAPI interface {
	CreateCompany(ctx context.Context, q postgres.Querier, code, name string) (*Company, error)
	GetCompany(ctx context.Context, id string) (*Company, error)
	ListCompanies(ctx context.Context, limit int, afterCode, afterID string) ([]Company, error)
	UpdateCompany(ctx context.Context, q postgres.Querier, id string, version int64, code, name string) (*Company, error)
}

type companyPayload struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type companyBody struct {
	ID        string    `json:"id"`
	Code      string    `json:"code"`
	Name      string    `json:"name"`
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"created_at"`
}

func toCompanyBody(company *Company) companyBody {
	return companyBody{ID: company.ID, Code: company.Code, Name: company.Name, Version: company.Version, CreatedAt: company.CreatedAt.UTC()}
}

func companyRoutes(api companyAPI, shell *httpapi.Shell) []contracts.Route {
	return []contracts.Route{
		{Method: http.MethodGet, Pattern: companyRoute, Permission: "org.facility.read", Handler: handleListCompanies(api)},
		{Method: http.MethodPost, Pattern: companyRoute, Permission: "org.facility.write", Idempotency: contracts.IdempotencyBusiness, Handler: handleCreateCompany(api, shell)},
		{Method: http.MethodGet, Pattern: companyRoute + "/{id}", Permission: "org.facility.read", Handler: handleGetCompany(api)},
		{Method: http.MethodPut, Pattern: companyRoute + "/{id}", Permission: "org.facility.write", Handler: handleUpdateCompany(api, shell)},
	}
}

func handleListCompanies(api companyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, err := httpapi.ParseLimit(r)
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		var afterCode, afterID string
		if raw := r.URL.Query().Get("cursor"); raw != "" {
			afterCode, afterID, err = httpapi.DecodeCursor(companyRoute, raw)
			if err != nil {
				httpapi.WriteProblemStatus(w, r, http.StatusBadRequest, "http.cursor_invalid", "The cursor is not valid for this collection.")
				return
			}
		}
		companies, err := api.ListCompanies(r.Context(), limit+1, afterCode, afterID)
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		var next *string
		if len(companies) > limit {
			companies = companies[:limit]
			cursor := httpapi.EncodeCursor(companyRoute, companies[len(companies)-1].Code, companies[len(companies)-1].ID)
			next = &cursor
		}
		items := make([]companyBody, 0, len(companies))
		for index := range companies {
			items = append(items, toCompanyBody(&companies[index]))
		}
		httpapi.WriteCollection(w, r, items, next)
	})
}

func handleCreateCompany(api companyAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			var payload companyPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			company, err := api.CreateCompany(ctx, q, payload.Code, payload.Name)
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{
				Status:   http.StatusCreated,
				Body:     toCompanyBody(company),
				Version:  company.Version,
				Location: companyRoute + "/" + company.ID,
			}, nil
		})
	})
}

func handleGetCompany(api companyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		company, err := api.GetCompany(r.Context(), r.PathValue("id"))
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		httpapi.WriteResource(w, r, http.StatusOK, toCompanyBody(company), company.Version)
	})
}

func handleUpdateCompany(api companyAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			var payload companyPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			company, err := api.UpdateCompany(ctx, q, id, version, payload.Code, payload.Name)
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusOK, Body: toCompanyBody(company), Version: company.Version}, nil
		})
	})
}
