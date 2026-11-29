package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/registry"
	"github.com/ivannau/hygieia-erp/internal/platform/audit"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/policy"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const routeGraphFingerprintKey = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="

// inertQuerier satisfies the composition root's handler precondition. A
// request that reaches a query before the idempotency gate is a test failure
// because this querier returns no rows.
type inertQuerier struct{}

func (inertQuerier) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (inertQuerier) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }

func (inertQuerier) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

type callbackTx struct{}

func (callbackTx) Run(ctx context.Context, _ postgres.Isolation, fn postgres.TxFunc) error {
	return fn(ctx, nil)
}

// busyStore answers every claim with ErrClaimBusy, so reaching the claim is
// visible as a 409 without executing a command.
type busyStore struct {
	claims int
}

func (s *busyStore) Claim(context.Context, postgres.Querier, idempotency.Record) (bool, error) {
	s.claims++
	return false, idempotency.ErrClaimBusy
}

func (s *busyStore) Find(context.Context, postgres.Querier, idempotency.Scope, string) (*idempotency.Found, error) {
	return nil, nil
}

func (s *busyStore) Complete(context.Context, postgres.Querier, string, idempotency.StoredResponse, int) error {
	return nil
}

func routeGraphRequest(target, key string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	request.Header.Set("X-Dev-Subject", "route.graph")
	request.Header.Set("X-Dev-Company", "company-1")
	request.Header.Set("X-Dev-Facility", "facility-1")
	return request
}

func routeGraphProblemCode(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("problem body is not JSON: %v", err)
	}
	return body.Code
}

// TestEveryPOSTRouteClaimsAnIdempotencyKey walks the composed module graph and
// proves every POST route reaches the idempotency shell: a request without a
// key is rejected before the transaction, and a keyed request reaches the
// claim.
func TestEveryPOSTRouteClaimsAnIdempotencyKey(t *testing.T) {
	keys, err := idempotency.NewFingerprinter(routeGraphFingerprintKey, true)
	if err != nil {
		t.Fatalf("fingerprinter: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := &busyStore{}
	shell := httpapi.NewShell(callbackTx{}, store, keys, ids.New(), logger, &audit.LogRecorder{Logger: logger})
	graph, err := registry.New(Modules(Deps{Querier: inertQuerier{}, Shell: shell, IDs: ids.New()}))
	if err != nil {
		t.Fatalf("module graph: %v", err)
	}
	server := httpapi.New(httpapi.Options{
		Addr:     ":0",
		Logger:   logger,
		Registry: graph,
		Policy:   policy.AllowAll{},
		DevMode:  true,
	})

	posts := 0
	for _, module := range graph.Order() {
		for _, route := range module.Routes() {
			if route.Method != http.MethodPost {
				continue
			}
			posts++
			t.Run(module.ID()+route.Pattern, func(t *testing.T) {
				missing := httptest.NewRecorder()
				server.Handler().ServeHTTP(missing, routeGraphRequest(route.Pattern, ""))
				if missing.Code != http.StatusBadRequest {
					t.Fatalf("missing key status = %d, want 400: %s", missing.Code, missing.Body.String())
				}
				if got := routeGraphProblemCode(t, missing); got != "http.idempotency_key_invalid" {
					t.Fatalf("missing key code = %q", got)
				}

				keyed := httptest.NewRecorder()
				server.Handler().ServeHTTP(keyed, routeGraphRequest(route.Pattern, "route-graph-key-1234"))
				if keyed.Code != http.StatusConflict {
					t.Fatalf("keyed status = %d, want 409: %s", keyed.Code, keyed.Body.String())
				}
				if got := routeGraphProblemCode(t, keyed); got != "http.idempotency_in_progress" {
					t.Fatalf("keyed code = %q", got)
				}
			})
		}
	}
	if posts == 0 {
		t.Fatal("the module graph declares no POST route")
	}
	if store.claims != posts {
		t.Fatalf("claims = %d, want one per POST route (%d)", store.claims, posts)
	}
}
