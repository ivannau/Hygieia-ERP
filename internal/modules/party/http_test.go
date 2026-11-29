package party

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/audit"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const testFingerprintKey = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="

type stubTx struct{}

func (stubTx) Run(ctx context.Context, _ postgres.Isolation, fn postgres.TxFunc) error {
	return fn(ctx, nil)
}

type stubStore struct{ claimed bool }

func (s stubStore) Claim(context.Context, postgres.Querier, idempotency.Record) (bool, error) {
	return s.claimed, nil
}

func (s stubStore) Find(context.Context, postgres.Querier, idempotency.Scope, string) (*idempotency.Found, error) {
	return nil, nil
}

func (s stubStore) Complete(context.Context, postgres.Querier, string, idempotency.StoredResponse, int) error {
	return nil
}

func testShell(t *testing.T) *httpapi.Shell {
	t.Helper()
	keys, err := idempotency.NewFingerprinter(testFingerprintKey, true)
	if err != nil {
		t.Fatalf("fingerprinter: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return httpapi.NewShell(stubTx{}, stubStore{claimed: true}, keys, ids.New(), logger, &audit.LogRecorder{Logger: logger})
}

type fakePartyAPI struct {
	failure error
}

func (f *fakePartyAPI) Create(_ context.Context, _ postgres.Querier, scope contracts.TenantScope, input Input) (*Party, error) {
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

func (f *fakePartyAPI) Update(_ context.Context, _ postgres.Querier, scope contracts.TenantScope, id string, version int64, input Input) (*Party, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return &Party{ID: id, CompanyID: scope.CompanyID, FacilityID: scope.FacilityID, Kind: input.Kind, DisplayName: input.DisplayName, Version: version + 1}, nil
}

func partyMux(t *testing.T, api partyAPI) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	for _, route := range partyRoutes(api, testShell(t)) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

func withScope(request *http.Request) *http.Request {
	ctx := tenancy.With(request.Context(), contracts.TenantScope{CompanyID: "company-1", FacilityID: "facility-1"})
	ctx = auth.With(ctx, auth.Principal{Issuer: "urn:test", Subject: "tester"})
	return request.WithContext(ctx)
}

func TestPartyRequiresTenantScope(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/party/parties", nil)
	partyMux(t, &fakePartyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", recorder.Code)
	}
}

func TestCreateParty(t *testing.T) {
	request := withScope(httptest.NewRequest(http.MethodPost, "/api/v1/party/parties", strings.NewReader(`{"kind":"person","display_name":"Budi"}`)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "test-key-1234")
	request = request.WithContext(httpapi.WithIdempotencyClass(request.Context(), contracts.IdempotencyBusiness))
	recorder := httptest.NewRecorder()
	partyMux(t, &fakePartyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q", got)
	}
}

func TestUpdatePartyRequiresIfMatch(t *testing.T) {
	request := withScope(httptest.NewRequest(http.MethodPut, "/api/v1/party/parties/party-1", strings.NewReader(`{"kind":"person","display_name":"Budi"}`)))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	partyMux(t, &fakePartyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusPreconditionRequired {
		t.Fatalf("status = %d, want 428", recorder.Code)
	}
}

func TestUpdatePartyConflict(t *testing.T) {
	request := withScope(httptest.NewRequest(http.MethodPut, "/api/v1/party/parties/party-1", strings.NewReader(`{"kind":"person","display_name":"Budi"}`)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("If-Match", `"v1"`)
	recorder := httptest.NewRecorder()
	partyMux(t, &fakePartyAPI{failure: ErrVersionConflict}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusPreconditionFailed {
		t.Fatalf("status = %d, want 412", recorder.Code)
	}
}
