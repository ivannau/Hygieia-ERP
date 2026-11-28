package org

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeCompanyAPI struct {
	failure error
	version int64
}

func (f *fakeCompanyAPI) CreateCompany(_ context.Context, code, name string) (*Company, error) {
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

func (f *fakeCompanyAPI) UpdateCompany(_ context.Context, id string, version int64, code, name string) (*Company, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	return &Company{ID: id, Code: code, Name: name, Version: version + 1}, nil
}

func companyMux(api companyAPI) http.Handler {
	mux := http.NewServeMux()
	for _, route := range companyRoutes(api) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

func TestCreateCompany(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/org/companies", strings.NewReader(`{"code":"RS","name":"Rumah Sakit"}`))
	request.Header.Set("Content-Type", "application/json")
	companyMux(&fakeCompanyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", recorder.Code)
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
	request := httptest.NewRequest(http.MethodPut, "/api/v1/org/companies/company-1", strings.NewReader(`{"code":"RS","name":"X"}`))
	request.Header.Set("Content-Type", "application/json")
	companyMux(&fakeCompanyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusPreconditionRequired {
		t.Fatalf("status = %d, want 428", recorder.Code)
	}
}

func TestUpdateConflict(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/api/v1/org/companies/company-1", strings.NewReader(`{"code":"RS","name":"X"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("If-Match", `"v3"`)
	companyMux(&fakeCompanyAPI{failure: ErrVersionConflict}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusPreconditionFailed {
		t.Fatalf("status = %d, want 412", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "org.version_conflict") {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}

func TestGetCompanyNotFound(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/org/companies/missing", nil)
	companyMux(&fakeCompanyAPI{failure: ErrCompanyNotFound}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", recorder.Code)
	}
}

func TestListCompanies(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/org/companies", nil)
	companyMux(&fakeCompanyAPI{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), `"items"`) || !strings.Contains(recorder.Body.String(), `"next_cursor":null`) {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}
