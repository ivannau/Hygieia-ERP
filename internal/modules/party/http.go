package party

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
)

type partyAPI interface {
	Create(ctx context.Context, scope contracts.TenantScope, input Input) (*Party, error)
	Get(ctx context.Context, scope contracts.TenantScope, id string) (*Party, error)
	List(ctx context.Context, scope contracts.TenantScope) ([]Party, error)
	Update(ctx context.Context, scope contracts.TenantScope, id string, version int64, input Input) (*Party, error)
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

func partyRoutes(api partyAPI) []contracts.Route {
	return []contracts.Route{
		{Method: http.MethodGet, Pattern: "/api/v1/party/parties", Permission: "party.party.read", Handler: handleListParties(api)},
		{Method: http.MethodPost, Pattern: "/api/v1/party/parties", Permission: "party.party.write", Handler: handleCreateParty(api)},
		{Method: http.MethodGet, Pattern: "/api/v1/party/parties/{id}", Permission: "party.party.read", Handler: handleGetParty(api)},
		{Method: http.MethodPut, Pattern: "/api/v1/party/parties/{id}", Permission: "party.party.write", Handler: handleUpdateParty(api)},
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
			httpapi.WriteKind(w, err)
			return
		}
		values, err := api.List(r.Context(), scope)
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		bodies := make([]partyBody, 0, len(values))
		for index := range values {
			bodies = append(bodies, toPartyBody(&values[index]))
		}
		httpapi.WriteJSON(w, http.StatusOK, bodies)
	})
}

func handleCreateParty(api partyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteKind(w, err)
			return
		}
		var payload partyPayload
		if !httpapi.DecodeJSON(w, r, &payload) {
			return
		}
		created, err := api.Create(r.Context(), scope, toInput(payload))
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		w.Header().Set("Location", "/api/v1/party/parties/"+created.ID)
		httpapi.SetETag(w, created.Version)
		httpapi.WriteJSON(w, http.StatusCreated, toPartyBody(created))
	})
}

func handleGetParty(api partyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteKind(w, err)
			return
		}
		value, err := api.Get(r.Context(), scope, r.PathValue("id"))
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		httpapi.SetETag(w, value.Version)
		httpapi.WriteJSON(w, http.StatusOK, toPartyBody(value))
	})
}

func handleUpdateParty(api partyAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope, ok, err := scopeOf(r)
		if !ok {
			httpapi.WriteKind(w, err)
			return
		}
		version, err := httpapi.IfMatchVersion(r)
		if errors.Is(err, httpapi.ErrPreconditionRequired) {
			httpapi.WritePrecondition(w)
			return
		}
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		var payload partyPayload
		if !httpapi.DecodeJSON(w, r, &payload) {
			return
		}
		updated, err := api.Update(r.Context(), scope, r.PathValue("id"), version, toInput(payload))
		if err != nil {
			httpapi.WriteKind(w, err)
			return
		}
		httpapi.SetETag(w, updated.Version)
		httpapi.WriteJSON(w, http.StatusOK, toPartyBody(updated))
	})
}
