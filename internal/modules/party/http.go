package party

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

const partyRoute = "/api/v1/party/parties"

type partyAPI interface {
	Create(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, input Input) (*Party, error)
	Get(ctx context.Context, scope contracts.TenantScope, id string) (*Party, error)
	List(ctx context.Context, scope contracts.TenantScope, limit int, afterName, afterID string) ([]Party, error)
	Update(ctx context.Context, q postgres.Querier, scope contracts.TenantScope, id string, version int64, input Input) (*Party, error)
}

type partyPayload struct {
	Kind        Kind   `json:"kind"`
	DisplayName string `json:"display_name"`
	ExternalRef string `json:"external_ref"`
}

type partyBody struct {
	ID          string    `json:"id"`
	Kind        Kind      `json:"kind"`
	DisplayName string    `json:"display_name"`
	ExternalRef string    `json:"external_ref"`
	Version     int64     `json:"version"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func toPartyBody(value *Party) partyBody {
	return partyBody{
		ID:          value.ID,
		Kind:        value.Kind,
		DisplayName: value.DisplayName,
		ExternalRef: value.ExternalRef,
		Version:     value.Version,
		CreatedAt:   value.CreatedAt.UTC(),
		UpdatedAt:   value.UpdatedAt.UTC(),
	}
}

func toInput(payload partyPayload) Input {
	return Input{Kind: payload.Kind, DisplayName: payload.DisplayName, ExternalRef: payload.ExternalRef}
}

func partyRoutes(api partyAPI, shell *httpapi.Shell) []contracts.Route {
	return []contracts.Route{
		{Method: http.MethodGet, Pattern: partyRoute, Permission: "party.party.read", Handler: handleListParties(api)},
		{Method: http.MethodPost, Pattern: partyRoute, Permission: "party.party.write", Idempotency: contracts.IdempotencyBusiness, Handler: handleCreateParty(api, shell)},
		{Method: http.MethodGet, Pattern: partyRoute + "/{id}", Permission: "party.party.read", Handler: handleGetParty(api)},
		{Method: http.MethodPut, Pattern: partyRoute + "/{id}", Permission: "party.party.write", Handler: handleUpdateParty(api, shell)},
	}
}

func scopeOf(r *http.Request) (contracts.TenantScope, bool, error) {
	scope, err := tenancy.Require(r.Context())
	if err != nil {
		return contracts.TenantScope{}, false, err
	}
	return scope, true, nil
}

func handleListParties(api partyAPI) http.Handler {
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
		var afterName, afterID string
		if raw := r.URL.Query().Get("cursor"); raw != "" {
			afterName, afterID, err = httpapi.DecodeCursor(partyRoute, raw)
			if err != nil {
				httpapi.WriteProblemStatus(w, r, http.StatusBadRequest, "http.cursor_invalid", "The cursor is not valid for this collection.")
				return
			}
		}
		values, err := api.List(r.Context(), scope, limit+1, afterName, afterID)
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		var next *string
		if len(values) > limit {
			values = values[:limit]
			cursor := httpapi.EncodeCursor(partyRoute, values[len(values)-1].DisplayName, values[len(values)-1].ID)
			next = &cursor
		}
		items := make([]partyBody, 0, len(values))
		for index := range values {
			items = append(items, toPartyBody(&values[index]))
		}
		httpapi.WriteCollection(w, r, items, next)
	})
}

func handleCreateParty(api partyAPI, shell *httpapi.Shell) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		shell.RunIdempotent(w, r, func(ctx context.Context, q postgres.Querier, body []byte) (httpapi.Result, error) {
			var payload partyPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			created, err := api.Create(ctx, q, scope, toInput(payload))
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{
				Status:   http.StatusCreated,
				Body:     toPartyBody(created),
				Version:  created.Version,
				Location: partyRoute + "/" + created.ID,
			}, nil
		})
	})
}

func handleGetParty(api partyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteProblem(w, r, err)
			return
		}
		value, err := api.Get(r.Context(), scope, r.PathValue("id"))
		if err != nil {
			httpapi.WriteProblem(w, r, err)
			return
		}
		httpapi.WriteResource(w, r, http.StatusOK, toPartyBody(value), value.Version)
	})
}

func handleUpdateParty(api partyAPI, shell *httpapi.Shell) http.Handler {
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
			var payload partyPayload
			if err := httpapi.DecodeBody(body, &payload); err != nil {
				return httpapi.Result{}, err
			}
			updated, err := api.Update(ctx, q, scope, id, version, toInput(payload))
			if err != nil {
				return httpapi.Result{}, err
			}
			return httpapi.Result{Status: http.StatusOK, Body: toPartyBody(updated), Version: updated.Version}, nil
		})
	})
}
