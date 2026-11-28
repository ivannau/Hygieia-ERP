package party

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
)

type fakePartyAPI struct {
	failure error
}

func (f *fakePartyAPI) Create(_ context.Context, scope contracts.TenantScope, input Input) (*Party, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return &Party{ID: "party-1", CompanyID: scope.CompanyID, FacilityID: scope.FacilityID, Kind: input.Kind, DisplayName: input.DisplayName, Version: 1}, nil
}

func (f *fakePartyAPI) Get(_ context.Context, scope contracts.TenantScope, id string) (*Party, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return &Party{ID: id, CompanyID: scope.CompanyID, FacilityID: scope.FacilityID, Kind: Person, DisplayName: "Budi", Version: 1}, nil
}

func (f *fakePartyAPI) List(_ context.Context, _ contracts.TenantScope, _ int, _, _ string) ([]Party, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return []Party{{ID: "party-1", Kind: Person, DisplayName: "Budi", Version: 1}}, nil
}

func (f *fakePartyAPI) Update(_ context.Context, scope contracts.TenantScope, id string, version int64, input Input) (*Party, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return &Party{ID: id, CompanyID: scope.CompanyID, FacilityID: scope.FacilityID, Kind: input.Kind, DisplayName: input.DisplayName, Version: version + 1}, nil
}

func partyMux(api partyAPI) http.Handler {
	mux := http.NewServeMux()
	for _, route := range partyRoutes(api) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

func withScope(request *http.Request) *http.Request {
	ctx := tenancy.With(request.Context(), contracts.TenantScope{CompanyID: "company-1", FacilityID: "facility-1"})
	return request.WithContext(ctx)
}

func TestPartyRequiresTenantScope(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/party/parties", nil)
	partyMux(&fakePartyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", recorder.Code)
	}
}

func TestCreateParty(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := withScope(httptest.NewRequest(http.MethodPost, "/api/v1/party/parties",
		strings.NewReader(`{"kind":"person","display_name":"Budi"}`)))
	request.Header.Set("Content-Type", "application/json")
	partyMux(&fakePartyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q", got)
	}
}

func TestUpdatePartyRequiresIfMatch(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := withScope(httptest.NewRequest(http.MethodPut, "/api/v1/party/parties/party-1",
		strings.NewReader(`{"kind":"person","display_name":"Budi"}`)))
	request.Header.Set("Content-Type", "application/json")
	partyMux(&fakePartyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusPreconditionRequired {
		t.Fatalf("status = %d, want 428", recorder.Code)
	}
}

func TestUpdatePartyConflict(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := withScope(httptest.NewRequest(http.MethodPut, "/api/v1/party/parties/party-1",
		strings.NewReader(`{"kind":"person","display_name":"Budi"}`)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("If-Match", `"v1"`)
	partyMux(&fakePartyAPI{failure: ErrVersionConflict}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusPreconditionFailed {
		t.Fatalf("status = %d, want 412", recorder.Code)
	}
}
