package httpapi

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/registry"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
	"github.com/ivannau/hygieia-erp/internal/platform/policy"
)

type testModule struct {
	routes []contracts.Route
}

func (m testModule) ID() string                              { return "test" }
func (m testModule) Schema() string                          { return "test" }
func (m testModule) Requires() []string                      { return nil }
func (m testModule) Migrations() fs.FS                       { return nil }
func (m testModule) Permissions() []contracts.Permission     { return nil }
func (m testModule) Routes() []contracts.Route               { return m.routes }
func (m testModule) Subscriptions() []contracts.Subscription { return nil }
func (m testModule) Start(context.Context) error             { return nil }
func (m testModule) Stop(context.Context) error              { return nil }

type denyAll struct{}

func (denyAll) Allowed(context.Context, auth.Principal, string) (bool, error) {
	return false, nil
}

func newServer(t *testing.T, devMode bool, decider policy.Decider, routes []contracts.Route) *Server {
	t.Helper()
	graph, err := registry.New([]contracts.Module{testModule{routes: routes}})
	if err != nil {
		t.Fatalf("registry.New: %v", err)
	}
	return New(Options{
		Addr:     ":0",
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Registry: graph,
		Policy:   decider,
		DevMode:  devMode,
	})
}

func pingHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
}

func protectedRoute() []contracts.Route {
	return []contracts.Route{{
		Method:     http.MethodGet,
		Pattern:    "/api/v1/test/ping",
		Permission: "test.ping",
		Handler:    pingHandler(),
	}}
}

func TestHealthz(t *testing.T) {
	server := newServer(t, false, policy.AllowAll{}, nil)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	if recorder.Header().Get("X-Request-ID") == "" {
		t.Fatal("request id header is missing")
	}
}

func TestProtectedRouteRejectsAnonymousCaller(t *testing.T) {
	server := newServer(t, false, policy.AllowAll{}, protectedRoute())
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/test/ping", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recorder.Code)
	}
}

func TestProtectedRouteAllowsDevPrincipal(t *testing.T) {
	server := newServer(t, true, policy.AllowAll{}, protectedRoute())
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/test/ping", nil)
	request.Header.Set("X-Dev-Subject", "dev.cashier")
	request.Header.Set("X-Dev-Company", "company-1")
	request.Header.Set("X-Dev-Facility", "facility-1")
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", recorder.Code)
	}
}

func TestProtectedRouteDeniedByPolicy(t *testing.T) {
	server := newServer(t, true, denyAll{}, protectedRoute())
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/test/ping", nil)
	request.Header.Set("X-Dev-Subject", "dev.cashier")
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", recorder.Code)
	}
}
