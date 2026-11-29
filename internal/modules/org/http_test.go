package org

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

func idempotent(request *http.Request) *http.Request {
	ctx := auth.With(request.Context(), auth.Principal{Issuer: "urn:test", Subject: "tester"})
	ctx = httpapi.WithIdempotencyClass(ctx, contracts.IdempotencyBusiness)
	return request.WithContext(ctx)
}

type fakeCompanyAPI struct {
	failure error
}

func (f *fakeCompanyAPI) CreateCompany(_ context.Context, _ postgres.Querier, code, name string) (*Company, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return &Company{ID: "company-1", Code: code, Name: name, Version: 1}, nil
}

func (f *fakeCompanyAPI) GetCompany(_ context.Context, id string) (*Company, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return &Company{ID: id, Code: "RS", Name: "Rumah Sakit", Version: 2}, nil
}

func (f *fakeCompanyAPI) ListCompanies(_ context.Context, _ int, _, _ string) ([]Company, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return []Company{{ID: "company-1", Code: "RS", Name: "Rumah Sakit", Version: 1}}, nil
}

func (f *fakeCompanyAPI) UpdateCompany(_ context.Context, _ postgres.Querier, id string, version int64, code, name string) (*Company, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return &Company{ID: id, Code: code, Name: name, Version: version + 1}, nil
}

func companyMux(t *testing.T, api companyAPI) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	for _, route := range companyRoutes(api, testShell(t)) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

func TestCreateCompany(t *testing.T) {
	request := idempotent(httptest.NewRequest(http.MethodPost, "/api/v1/org/companies", strings.NewReader(`{"code":"RS","name":"Rumah Sakit"}`)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "test-key-1234")
	recorder := httptest.NewRecorder()
	companyMux(t, &fakeCompanyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q", got)
	}
	if got := recorder.Header().Get("Location"); got != "/api/v1/org/companies/company-1" {
		t.Fatalf("location = %q", got)
	}
}

func TestUpdateRequiresIfMatch(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := idempotent(httptest.NewRequest(http.MethodPut, "/api/v1/org/companies/company-1", strings.NewReader(`{"code":"RS","name":"X"}`)))
	request.Header.Set("Content-Type", "application/json")
	companyMux(t, &fakeCompanyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusPreconditionRequired {
		t.Fatalf("status = %d, want 428", recorder.Code)
	}
}

func TestUpdateConflict(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := idempotent(httptest.NewRequest(http.MethodPut, "/api/v1/org/companies/company-1", strings.NewReader(`{"code":"RS","name":"X"}`)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("If-Match", `"v3"`)
	companyMux(t, &fakeCompanyAPI{failure: ErrVersionConflict}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusPreconditionFailed {
		t.Fatalf("status = %d, want 412", recorder.Code)
	}
}

func TestGetCompanyNotFound(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/org/companies/missing", nil)
	companyMux(t, &fakeCompanyAPI{failure: ErrCompanyNotFound}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", recorder.Code)
	}
}

func TestListCompanies(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/org/companies", nil)
	companyMux(t, &fakeCompanyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), `"items"`) || !strings.Contains(recorder.Body.String(), `"next_cursor":null`) {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}
