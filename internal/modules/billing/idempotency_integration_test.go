//go:build integration

package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/clock"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/audit"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// integrationInstant pins the issue instant the end-to-end tests assert, so
// issued_at proves the injected clock rather than wall time.
func integrationInstant() time.Time {
	return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
}

// integrationInvoiceMux wires the real shell, service, repository, and database
// behind the billing routes.
func integrationInvoiceMux(t *testing.T, pool *postgres.Pool) http.Handler {
	t.Helper()
	keys, err := idempotency.NewFingerprinter(testFingerprintKey, true)
	if err != nil {
		t.Fatalf("fingerprinter: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	shell := httpapi.NewShell(postgres.NewTxManager(pool), idempotency.NewRepository(), keys, ids.New(), logger,
		&audit.LogRecorder{Logger: logger})
	service := NewService(NewRepository(), pool.Querier(), ids.New(), clock.Fixed{T: integrationInstant()})
	mux := http.NewServeMux()
	for _, route := range invoiceRoutes(service, shell) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

// integrationScope is the idempotency lookup scope a request uses.
func integrationScope(scope contracts.TenantScope, path string) idempotency.Scope {
	return idempotency.Scope{
		Company:  scope.CompanyID,
		Facility: scope.FacilityID,
		Issuer:   "urn:hygieia:test",
		Subject:  "integration",
		Method:   http.MethodPost,
		Path:     path,
	}
}

// invoiceScopedRequest builds a request with the tenant scope, verified
// principal, and request identifier the platform would establish.
func invoiceScopedRequest(scope contracts.TenantScope, method, target, body, ifMatch, requestID string) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		request.Header.Set("If-Match", ifMatch)
	}
	ctx := tenancy.With(request.Context(), scope)
	ctx = auth.With(ctx, auth.Principal{Issuer: "urn:hygieia:test", Subject: "integration"})
	ctx = httpapi.WithRequestID(ctx, requestID)
	return request.WithContext(ctx)
}

// invoicePostRequest builds a money-class POST with an idempotency key.
func invoicePostRequest(scope contracts.TenantScope, target, body, ifMatch, key, requestID string) *http.Request {
	request := invoiceScopedRequest(scope, http.MethodPost, target, body, ifMatch, requestID)
	request.Header.Set("Idempotency-Key", key)
	ctx := httpapi.WithIdempotencyClass(request.Context(), contracts.IdempotencyMoney)
	return request.WithContext(ctx)
}

func invoiceBodyJSON(chargeID string, amountMinor int64) string {
	return fmt.Sprintf(`{"payer_code":"BPJS","encounter_ref":"encounter-it","currency":"IDR",`+
		`"lines":[{"charge_id":%q,"amount_minor":%d,"currency":"IDR"}]}`, chargeID, amountMinor)
}

type invoiceResponse struct {
	ID           string            `json:"id"`
	Version      int64             `json:"version"`
	Status       Status            `json:"status"`
	TotalMinor   int64             `json:"total_minor"`
	IssuedAt     *time.Time        `json:"issued_at"`
	EncounterRef string            `json:"encounter_ref"`
	Lines        []invoiceLineBody `json:"lines"`
}

func decodeInvoiceResponse(t *testing.T, recorder *httptest.ResponseRecorder) invoiceResponse {
	t.Helper()
	var body invoiceResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("invoice body is not JSON: %v", err)
	}
	return body
}

// invoiceIDFromLocation returns the identifier in an invoice Location header.
func invoiceIDFromLocation(t *testing.T, location string) string {
	t.Helper()
	prefix := invoiceRoute + "/"
	if !strings.HasPrefix(location, prefix) {
		t.Fatalf("location = %q, want the %s prefix", location, prefix)
	}
	id := strings.TrimPrefix(location, prefix)
	if id == "" || strings.Contains(id, "/") {
		t.Fatalf("location = %q, want one invoice id", location)
	}
	return id
}

func TestCreateInvoiceIdempotencyLifecycle(t *testing.T) {
	pool := testPool(t)
	mux := integrationInvoiceMux(t, pool)
	companyID, facilityID := uniqueScope("idem-create")
	scope := testScopeFor(companyID, facilityID)
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })
	body := invoiceBodyJSON("charge-1", 1250000)
	key := "it-" + ids.New().New()

	first := httptest.NewRecorder()
	mux.ServeHTTP(first, invoicePostRequest(scope, invoiceRoute, body, "", key, "req-first"))
	if first.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201: %s", first.Code, first.Body.String())
	}
	location := first.Header().Get("Location")
	invoiceID := invoiceIDFromLocation(t, location)
	if got := first.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if first.Body.Len() != 0 {
		t.Fatalf("create body = %q, want empty", first.Body.String())
	}
	if got := first.Header().Get("Idempotency-Replayed"); got != "" {
		t.Fatalf("first response is marked replayed: %q", got)
	}
	if got := invoiceRowCount(t, pool, companyID, facilityID); got != 1 {
		t.Fatalf("invoice rows = %d, want 1", got)
	}

	stored, err := idempotency.NewRepository().Find(context.Background(), pool.Querier(),
		integrationScope(scope, invoiceRoute), key)
	if err != nil {
		t.Fatalf("find idempotency record: %v", err)
	}
	if stored == nil {
		t.Fatal("idempotency record not found")
	}
	if len(stored.Response.Body) != 0 {
		t.Fatalf("money-class row stored a response body: %q", stored.Response.Body)
	}
	if stored.Response.ContentType != "" {
		t.Fatalf("money-class row stored a content type: %q", stored.Response.ContentType)
	}
	if stored.Response.Location != location || stored.Response.ETag != `"v1"` {
		t.Fatalf("stored response = %+v", stored.Response)
	}

	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, invoicePostRequest(scope, invoiceRoute, body, "", key, "req-replay"))
	if replay.Code != http.StatusCreated {
		t.Fatalf("replay status = %d, want 201: %s", replay.Code, replay.Body.String())
	}
	if got := replay.Header().Get("Location"); got != location {
		t.Fatalf("replay location = %q, want %q", got, location)
	}
	if got := replay.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("replay etag = %q, want \"v1\"", got)
	}
	if got := replay.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("Idempotency-Replayed = %q, want true", got)
	}
	if replay.Body.Len() != 0 {
		t.Fatalf("replay body = %q, want empty", replay.Body.String())
	}
	if got := invoiceRowCount(t, pool, companyID, facilityID); got != 1 {
		t.Fatalf("invoice rows after replay = %d, want 1", got)
	}

	reused := httptest.NewRecorder()
	mux.ServeHTTP(reused, invoicePostRequest(scope, invoiceRoute, invoiceBodyJSON("charge-1", 999000), "", key, "req-reused"))
	if reused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reused key status = %d, want 422: %s", reused.Code, reused.Body.String())
	}
	if got := problemCode(t, reused); got != "http.idempotency_key_reused" {
		t.Fatalf("reused key code = %q", got)
	}
	if got := invoiceRowCount(t, pool, companyID, facilityID); got != 1 {
		t.Fatalf("invoice rows after reuse = %d, want 1", got)
	}

	read := httptest.NewRecorder()
	mux.ServeHTTP(read, invoiceScopedRequest(scope, http.MethodGet, location, "", "", "req-get"))
	if read.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200: %s", read.Code, read.Body.String())
	}
	if got := read.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("get etag = %q, want \"v1\"", got)
	}
	invoice := decodeInvoiceResponse(t, read)
	if invoice.ID != invoiceID || invoice.Version != 1 || invoice.Status != StatusDraft || invoice.TotalMinor != 1250000 {
		t.Fatalf("created invoice = %+v", invoice)
	}
	if len(invoice.Lines) != 1 || invoice.Lines[0].ChargeID != "charge-1" {
		t.Fatalf("created invoice lines = %+v", invoice.Lines)
	}
}

func TestConcurrentCreateInvoiceClaimsOnce(t *testing.T) {
	pool := testPool(t)
	mux := integrationInvoiceMux(t, pool)
	companyID, facilityID := uniqueScope("idem-concurrent")
	scope := testScopeFor(companyID, facilityID)
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })
	body := invoiceBodyJSON("charge-1", 1250000)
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
			mux.ServeHTTP(recorder, invoicePostRequest(scope, invoiceRoute, body, "", key, fmt.Sprintf("req-%d", position)))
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
		if got := recorder.Header().Get("ETag"); got != `"v1"` {
			t.Fatalf("writer %d etag = %q, want \"v1\"", position, got)
		}
		idsSeen[invoiceIDFromLocation(t, recorder.Header().Get("Location"))] = true
	}
	if len(idsSeen) != 1 {
		t.Fatalf("distinct invoice ids = %d, want 1", len(idsSeen))
	}
	if got := invoiceRowCount(t, pool, companyID, facilityID); got != 1 {
		t.Fatalf("invoice rows = %d, want 1", got)
	}
}

// TestIssueInvoiceIdempotency drives draft -> issued through the real shell,
// service, repository, and database: issued_at comes from the injected clock, a
// replay returns the same ETag with no body, the money-class row stores no body,
// and reusing the key with another body is 422.
func TestIssueInvoiceIdempotency(t *testing.T) {
	pool := testPool(t)
	mux := integrationInvoiceMux(t, pool)
	companyID, facilityID := uniqueScope("idem-issue")
	scope := testScopeFor(companyID, facilityID)
	t.Cleanup(func() { deleteInvoicesForScope(t, pool, companyID, facilityID) })

	created := httptest.NewRecorder()
	mux.ServeHTTP(created, invoicePostRequest(scope, invoiceRoute, invoiceBodyJSON("charge-1", 1250000),
		"", "it-"+ids.New().New(), "req-create"))
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
	}
	location := created.Header().Get("Location")
	issueURL := location + "/issue"
	issueKey := "it-" + ids.New().New()

	issued := httptest.NewRecorder()
	mux.ServeHTTP(issued, invoicePostRequest(scope, issueURL, "", `"v1"`, issueKey, "req-issue"))
	if issued.Code != http.StatusOK {
		t.Fatalf("issue status = %d, want 200: %s", issued.Code, issued.Body.String())
	}
	if got := issued.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("issue etag = %q, want \"v2\"", got)
	}
	if issued.Body.Len() != 0 {
		t.Fatalf("issue body = %q, want empty", issued.Body.String())
	}
	if got := issued.Header().Get("Idempotency-Replayed"); got != "" {
		t.Fatalf("first issue is marked replayed: %q", got)
	}

	read := httptest.NewRecorder()
	mux.ServeHTTP(read, invoiceScopedRequest(scope, http.MethodGet, location, "", "", "req-get-issued"))
	if read.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200: %s", read.Code, read.Body.String())
	}
	if got := read.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("get etag = %q, want \"v2\"", got)
	}
	invoice := decodeInvoiceResponse(t, read)
	if invoice.Status != StatusIssued || invoice.Version != 2 {
		t.Fatalf("issued invoice = %+v", invoice)
	}
	if invoice.IssuedAt == nil || !invoice.IssuedAt.Equal(integrationInstant()) {
		t.Fatalf("issued_at = %v, want %v", invoice.IssuedAt, integrationInstant())
	}

	stored, err := idempotency.NewRepository().Find(context.Background(), pool.Querier(),
		integrationScope(scope, issueURL), issueKey)
	if err != nil {
		t.Fatalf("find issue idempotency record: %v", err)
	}
	if stored == nil {
		t.Fatal("issue idempotency record not found")
	}
	if len(stored.Response.Body) != 0 || stored.Response.ContentType != "" {
		t.Fatalf("money-class issue stored a body: %+v", stored.Response)
	}
	if stored.Response.Status != http.StatusOK || stored.Response.ETag != `"v2"` || stored.Response.Location != "" {
		t.Fatalf("issue stored response = %+v", stored.Response)
	}

	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, invoicePostRequest(scope, issueURL, "", `"v1"`, issueKey, "req-issue-replay"))
	if replay.Code != http.StatusOK {
		t.Fatalf("replay status = %d, want 200: %s", replay.Code, replay.Body.String())
	}
	if got := replay.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("replay etag = %q, want \"v2\"", got)
	}
	if got := replay.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("Idempotency-Replayed = %q, want true", got)
	}
	if replay.Body.Len() != 0 {
		t.Fatalf("replay body = %q, want empty", replay.Body.String())
	}

	reused := httptest.NewRecorder()
	mux.ServeHTTP(reused, invoicePostRequest(scope, issueURL, `{"unexpected":1}`, `"v1"`, issueKey, "req-issue-reused"))
	if reused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reused key status = %d, want 422: %s", reused.Code, reused.Body.String())
	}
	if got := problemCode(t, reused); got != "http.idempotency_key_reused" {
		t.Fatalf("reused key code = %q", got)
	}

	stale := httptest.NewRecorder()
	mux.ServeHTTP(stale, invoicePostRequest(scope, issueURL, "", `"v1"`, "it-"+ids.New().New(), "req-issue-stale"))
	if stale.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale issue status = %d, want 412: %s", stale.Code, stale.Body.String())
	}
	if got := problemCode(t, stale); got != "billing.invoice.version_conflict" {
		t.Fatalf("stale issue code = %q", got)
	}

	verified := httptest.NewRecorder()
	mux.ServeHTTP(verified, invoiceScopedRequest(scope, http.MethodGet, location, "", "", "req-get-final"))
	if verified.Code != http.StatusOK {
		t.Fatalf("final get status = %d, want 200: %s", verified.Code, verified.Body.String())
	}
	final := decodeInvoiceResponse(t, verified)
	if final.Status != StatusIssued || final.Version != 2 {
		t.Fatalf("stale issue changed the invoice: %+v", final)
	}
}
