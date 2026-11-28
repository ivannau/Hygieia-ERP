package org

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
)

// companyAPI is the handler-facing surface of Service, so transport tests need
// no database.
type companyAPI interface {
	CreateCompany(ctx context.Context, code, name string) (*Company, error)
	GetCompany(ctx context.Context, id string) (*Company, error)
	ListCompanies(ctx context.Context) ([]Company, error)
	UpdateCompany(ctx context.Context, id string, version int64, code, name string) (*Company, error)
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

func companyRoutes(api companyAPI) []contracts.Route {
	return []contracts.Route{
		{
			Method:     http.MethodGet,
			Pattern:    "/api/v1/org/companies",
			Permission: "org.facility.read",
			Handler:    handleListCompanies(api),
		},
		{
			Method:     http.MethodPost,
			Pattern:    "/api/v1/org/companies",
			Permission: "org.facility.write",
			Handler:    handleCreateCompany(api),
		},
		{
			Method:     http.MethodGet,
			Pattern:    "/api/v1/org/companies/{id}",
			Permission: "org.facility.read",
			Handler:    handleGetCompany(api),
		},
		{
			Method:     http.MethodPut,
			Pattern:    "/api/v1/org/companies/{id}",
			Permission: "org.facility.write",
			Handler:    handleUpdateCompany(api),
		},
	}
}

func handleListCompanies(api companyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		companies, err := api.ListCompanies(r.Context())
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		bodies := make([]companyBody, 0, len(companies))
		for index := range companies {
			bodies = append(bodies, toCompanyBody(&companies[index]))
		}
		httpapi.WriteJSON(w, http.StatusOK, bodies)
	})
}

func handleCreateCompany(api companyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload companyPayload
		if !httpapi.DecodeJSON(w, r, &payload) {
			return
		}
		company, err := api.CreateCompany(r.Context(), payload.Code, payload.Name)
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		w.Header().Set("Location", "/api/v1/org/companies/"+company.ID)
		httpapi.SetETag(w, company.Version)
		httpapi.WriteJSON(w, http.StatusCreated, toCompanyBody(company))
	})
}

func handleGetCompany(api companyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		company, err := api.GetCompany(r.Context(), r.PathValue("id"))
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		httpapi.SetETag(w, company.Version)
		httpapi.WriteJSON(w, http.StatusOK, toCompanyBody(company))
	})
}

func handleUpdateCompany(api companyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version, err := httpapi.IfMatchVersion(r)
		if errors.Is(err, httpapi.ErrPreconditionRequired) {
			httpapi.WritePrecondition(w)
			return
		}
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		var payload companyPayload
		if !httpapi.DecodeJSON(w, r, &payload) {
			return
		}
		company, err := api.UpdateCompany(r.Context(), r.PathValue("id"), version, payload.Code, payload.Name)
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		httpapi.SetETag(w, company.Version)
		httpapi.WriteJSON(w, http.StatusOK, toCompanyBody(company))
	})
}
