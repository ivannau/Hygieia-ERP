package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ivannau/hygieia-erp/internal/platform/policy"
)

func TestUnauthorizedResponseIsProblem(t *testing.T) {
	server := newServer(t, false, policy.AllowAll{}, protectedRoute())
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/test/ping", nil))

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("content-type = %q", got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache-control = %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	for _, member := range []string{"type", "title", "status", "detail", "instance", "code", "correlation_id", "retryable"} {
		if _, present := body[member]; !present {
			t.Errorf("problem is missing %q", member)
		}
	}
	if body["correlation_id"] != recorder.Header().Get("X-Request-ID") {
		t.Errorf("correlation_id %v does not match X-Request-ID %q", body["correlation_id"], recorder.Header().Get("X-Request-ID"))
	}
	if body["status"] != float64(http.StatusUnauthorized) {
		t.Errorf("status member = %v", body["status"])
	}
}

func TestUnknownRouteAndMethodAreProblems(t *testing.T) {
	server := newServer(t, false, policy.AllowAll{}, protectedRoute())

	missing := httptest.NewRecorder()
	server.Handler().ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/api/v1/nope", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("unknown route status = %d", missing.Code)
	}
	if missing.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("unknown route content-type = %q", missing.Header().Get("Content-Type"))
	}

	wrongMethod := httptest.NewRecorder()
	server.Handler().ServeHTTP(wrongMethod, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if wrongMethod.Code != http.StatusMethodNotAllowed {
		t.Fatalf("wrong method status = %d", wrongMethod.Code)
	}
	if got := wrongMethod.Header().Get("Allow"); got != "GET" {
		t.Fatalf("allow = %q", got)
	}
}
