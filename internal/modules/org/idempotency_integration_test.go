//go:build integration

package org

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

func integrationCompanyMux(t *testing.T, pool *postgres.Pool) http.Handler {
	t.Helper()
	keys, err := idempotency.NewFingerprinter(testFingerprintKey, true)
	if err != nil {
		t.Fatalf("fingerprinter: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	shell := httpapi.NewShell(postgres.NewTxManager(pool), idempotency.NewRepository(), keys, ids.New(), logger,
		&audit.LogRecorder{Logger: logger})
	service := NewService(NewRepository(), pool.Querier(), ids.New())
	mux := http.NewServeMux()
	for _, route := range companyRoutes(service, shell) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

func companyCreateRequest(target, key, body, requestID string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	ctx := tenancy.With(request.Context(), contracts.TenantScope{CompanyID: "company-it", FacilityID: "facility-it"})
	ctx = auth.With(ctx, auth.Principal{Issuer: "urn:hygieia:test", Subject: "integration"})
	ctx = httpapi.WithIdempotencyClass(ctx, contracts.IdempotencyBusiness)
	ctx = httpapi.WithRequestID(ctx, requestID)
	return request.WithContext(ctx)
}

func companyBodyJSON(code, name string) string {
	return fmt.Sprintf(`{"code":%q,"name":%q}`, code, name)
}

func responseProblemCode(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("problem body is not JSON: %v", err)
	}
	return body.Code
}

func TestCreateCompanyIdempotencyLifecycle(t *testing.T) {
	pool := testPool(t)
	mux := integrationCompanyMux(t, pool)
	code := "IT-" + ids.New().New()[:10]
	body := companyBodyJSON(code, "Rumah Sakit")
	key := "it-" + ids.New().New()

	first := httptest.NewRecorder()
	mux.ServeHTTP(first, companyCreateRequest("/api/v1/org/companies", key, body, "req-first"))
	if first.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201: %s", first.Code, first.Body.String())
	}
	var created companyBody
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil {
		t.Fatalf("first body is not JSON: %v", err)
	}
	if created.ID == "" || created.Version != 1 {
		t.Fatalf("created = %+v", created)
	}
	companyID := created.ID
	t.Cleanup(func() { deleteCompanyRow(t, pool, companyID) })
	if got := first.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if got := first.Header().Get("Idempotency-Replayed"); got != "" {
		t.Fatalf("first response is marked replayed: %q", got)
	}
	if got := companyRowCountByCode(t, pool, code); got != 1 {
		t.Fatalf("company rows = %d, want 1", got)
	}

	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, companyCreateRequest("/api/v1/org/companies", key, body, "req-replay"))
	if replay.Code != http.StatusCreated {
		t.Fatalf("replay status = %d, want 201: %s", replay.Code, replay.Body.String())
	}
	if got := replay.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("Idempotency-Replayed = %q, want true", got)
	}
	var replayed companyBody
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil {
		t.Fatalf("replay body is not JSON: %v", err)
	}
	if replayed.ID != companyID {
		t.Fatalf("replay id = %q, want %q", replayed.ID, companyID)
	}
	if got := replay.Body.String(); got != first.Body.String() {
		t.Fatalf("replay body = %s, want the stored %s", got, first.Body.String())
	}
	if got := companyRowCountByCode(t, pool, code); got != 1 {
		t.Fatalf("company rows after replay = %d, want 1", got)
	}

	reused := httptest.NewRecorder()
	mux.ServeHTTP(reused, companyCreateRequest("/api/v1/org/companies", key, companyBodyJSON(code, "Klinik"), "req-reused"))
	if reused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reused key status = %d, want 422: %s", reused.Code, reused.Body.String())
	}
	if got := responseProblemCode(t, reused); got != "http.idempotency_key_reused" {
		t.Fatalf("reused key code = %q", got)
	}
	if got := companyRowCountByCode(t, pool, code); got != 1 {
		t.Fatalf("company rows after reuse = %d, want 1", got)
	}

	missing := httptest.NewRecorder()
	mux.ServeHTTP(missing, companyCreateRequest("/api/v1/org/companies", "", body, "req-missing"))
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("missing key status = %d, want 400: %s", missing.Code, missing.Body.String())
	}
	if got := responseProblemCode(t, missing); got != "http.idempotency_key_invalid" {
		t.Fatalf("missing key code = %q", got)
	}

	query := httptest.NewRecorder()
	mux.ServeHTTP(query, companyCreateRequest("/api/v1/org/companies?debug=1", key, body, "req-query"))
	if query.Code != http.StatusBadRequest {
		t.Fatalf("query string status = %d, want 400: %s", query.Code, query.Body.String())
	}
	if got := responseProblemCode(t, query); got != "http.query_not_allowed" {
		t.Fatalf("query string code = %q", got)
	}
}

func TestConcurrentCreateCompanyClaimsOnce(t *testing.T) {
	pool := testPool(t)
	mux := integrationCompanyMux(t, pool)
	code := "IT-" + ids.New().New()[:10]
	body := companyBodyJSON(code, "Rumah Sakit")
	key := "it-" + ids.New().New()

	const writers = 8
	recorders := make([]*httptest.ResponseRecorder, writers)
	var group sync.WaitGroup
	start := make(chan struct{})
	for position := 0; position < writers; position++ {
		group.Add(1)
		go func(position int) {
			defer group.Done()
			<-start
			recorder := httptest.NewRecorder()
			mux.ServeHTTP(recorder, companyCreateRequest("/api/v1/org/companies", key, body, fmt.Sprintf("req-%d", position)))
			recorders[position] = recorder
		}(position)
	}
	close(start)
	group.Wait()

	idsSeen := make(map[string]bool, writers)
	for position, recorder := range recorders {
		if recorder.Code != http.StatusCreated {
			t.Fatalf("writer %d status = %d, want 201: %s", position, recorder.Code, recorder.Body.String())
		}
		var created companyBody
		if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil {
			t.Fatalf("writer %d body is not JSON: %v", position, err)
		}
		idsSeen[created.ID] = true
	}
	if len(idsSeen) != 1 {
		t.Fatalf("distinct company ids = %d, want 1", len(idsSeen))
	}
	if got := companyRowCountByCode(t, pool, code); got != 1 {
		t.Fatalf("company rows = %d, want 1", got)
	}
	for id := range idsSeen {
		companyID := id
		t.Cleanup(func() { deleteCompanyRow(t, pool, companyID) })
	}
}
