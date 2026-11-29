//go:build integration

package claims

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

// integrationInstant pins the lifecycle instant the end-to-end tests assert, so
// submitted_at and decided_at prove the injected clock rather than wall time.
func integrationInstant() time.Time {
	return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
}

func integrationClaimMux(t *testing.T, pool *postgres.Pool) http.Handler {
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
	for _, route := range claimRoutes(service, shell) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

// claimIntegrationScope is the idempotency scope a claim create request uses.
func claimIntegrationScope() idempotency.Scope {
	return idempotency.Scope{
		Company:  "company-claims-it",
		Facility: "facility-claims-it",
		Issuer:   "urn:hygieia:test",
		Subject:  "integration",
		Method:   http.MethodPost,
		Path:     claimRoute,
	}
}

// claimScopedRequest builds a claim request with the tenant scope and identity
// the platform would establish. A non-empty ifMatch supplies If-Match.
func claimScopedRequest(method, target, body, ifMatch, requestID string) *http.Request {
	scope := claimIntegrationScope()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		request.Header.Set("If-Match", ifMatch)
	}
	ctx := tenancy.With(request.Context(), contracts.TenantScope{CompanyID: scope.Company, FacilityID: scope.Facility})
	ctx = auth.With(ctx, auth.Principal{Issuer: scope.Issuer, Subject: scope.Subject})
	ctx = httpapi.WithRequestID(ctx, requestID)
	return request.WithContext(ctx)
}

func claimCreateRequest(target, key, body, requestID string) *http.Request {
	request := claimScopedRequest(http.MethodPost, target, body, "", requestID)
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	ctx := httpapi.WithIdempotencyClass(request.Context(), contracts.IdempotencyMoney)
	return request.WithContext(ctx)
}

// claimTransitionRequest builds a money-class lifecycle POST with If-Match.
func claimTransitionRequest(target, body, ifMatch, key, requestID string) *http.Request {
	request := claimScopedRequest(http.MethodPost, target, body, ifMatch, requestID)
	request.Header.Set("Idempotency-Key", key)
	ctx := httpapi.WithIdempotencyClass(request.Context(), contracts.IdempotencyMoney)
	return request.WithContext(ctx)
}

func claimBodyJSON(patientID string, amountMinor int64) string {
	return fmt.Sprintf(`{"patient_party_id":%q,"payer_code":"BPJS","payer_member_ref":"0001234567890",`+
		`"service_start":"2026-11-01","service_end":"2026-11-03","currency":"IDR",`+
		`"lines":[{"code_system":"INA-CBG","code":"K-1-10-0","amount_minor":%d,"currency":"IDR","source_ref":"invoice-line-1"}]}`,
		patientID, amountMinor)
}

func claimReplacementBodyJSON(patientID string) string {
	return fmt.Sprintf(`{"patient_party_id":%q,"payer_code":"BPJS","service_start":"2026-12-01",`+
		`"service_end":"2026-12-02","currency":"IDR","lines":[`+
		`{"code_system":"INA-CBG","code":"K-2-1","amount_minor":700000,"currency":"IDR"},`+
		`{"code_system":"INA-CBG","code":"K-2-2","amount_minor":300000,"currency":"IDR"}]}`,
		patientID)
}

func diagnosisReplacementBodyJSON() string {
	return `{"diagnoses":[{"system":"ICD-10","code":"A09","primary":true},` +
		`{"system":"ICD-10","code":"E86","primary":false}]}`
}

type diagnosisSetResponse struct {
	ClaimID   string          `json:"claim_id"`
	Version   int64           `json:"version"`
	Diagnoses []diagnosisBody `json:"diagnoses"`
}

func decodeDiagnosisSetResponse(t *testing.T, recorder *httptest.ResponseRecorder) diagnosisSetResponse {
	t.Helper()
	var body diagnosisSetResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("diagnosis body is not JSON: %v", err)
	}
	return body
}

type claimResponse struct {
	ID            string          `json:"id"`
	Version       int64           `json:"version"`
	ClaimedMinor  int64           `json:"claimed_minor"`
	ApprovedMinor *int64          `json:"approved_minor"`
	Status        Status          `json:"status"`
	PayerClaimRef string          `json:"payer_claim_ref"`
	SubmittedAt   *time.Time      `json:"submitted_at"`
	DecidedAt     *time.Time      `json:"decided_at"`
	Lines         []claimLineBody `json:"lines"`
}

func decodeClaimResponse(t *testing.T, recorder *httptest.ResponseRecorder) claimResponse {
	t.Helper()
	var body claimResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("claim body is not JSON: %v", err)
	}
	return body
}

func claimIDFromLocation(t *testing.T, location string) string {
	t.Helper()
	prefix := claimRoute + "/"
	if !strings.HasPrefix(location, prefix) {
		t.Fatalf("location = %q, want the %s prefix", location, prefix)
	}
	id := strings.TrimPrefix(location, prefix)
	if id == "" || strings.Contains(id, "/") {
		t.Fatalf("location = %q, want one claim id", location)
	}
	return id
}

func TestCreateClaimIdempotencyLifecycle(t *testing.T) {
	pool := testPool(t)
	mux := integrationClaimMux(t, pool)
	patientID := "party-" + ids.New().New()
	body := claimBodyJSON(patientID, 1250000)
	key := "it-" + ids.New().New()

	first := httptest.NewRecorder()
	mux.ServeHTTP(first, claimCreateRequest(claimRoute, key, body, "req-first"))
	if first.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201: %s", first.Code, first.Body.String())
	}
	location := first.Header().Get("Location")
	claimID := claimIDFromLocation(t, location)
	t.Cleanup(func() { deleteClaimByID(t, pool, claimID) })
	if got := first.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if first.Body.Len() != 0 {
		t.Fatalf("create body = %q, want empty", first.Body.String())
	}
	if got := first.Header().Get("Idempotency-Replayed"); got != "" {
		t.Fatalf("first response is marked replayed: %q", got)
	}
	if got := claimRowCountByPatient(t, pool, "company-claims-it", "facility-claims-it", patientID); got != 1 {
		t.Fatalf("claim rows = %d, want 1", got)
	}

	stored, err := idempotency.NewRepository().Find(context.Background(), pool.Querier(), claimIntegrationScope(), key)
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
	mux.ServeHTTP(replay, claimCreateRequest(claimRoute, key, body, "req-replay"))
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
	if got := claimRowCountByPatient(t, pool, "company-claims-it", "facility-claims-it", patientID); got != 1 {
		t.Fatalf("claim rows after replay = %d, want 1", got)
	}

	reused := httptest.NewRecorder()
	mux.ServeHTTP(reused, claimCreateRequest(claimRoute, key, claimBodyJSON(patientID, 999000), "req-reused"))
	if reused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reused key status = %d, want 422: %s", reused.Code, reused.Body.String())
	}
	if got := problemCode(t, reused); got != "http.idempotency_key_reused" {
		t.Fatalf("reused key code = %q", got)
	}
	if got := claimRowCountByPatient(t, pool, "company-claims-it", "facility-claims-it", patientID); got != 1 {
		t.Fatalf("claim rows after reuse = %d, want 1", got)
	}
}

func TestConcurrentCreateClaimClaimsOnce(t *testing.T) {
	pool := testPool(t)
	mux := integrationClaimMux(t, pool)
	patientID := "party-" + ids.New().New()
	body := claimBodyJSON(patientID, 1250000)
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
			mux.ServeHTTP(recorder, claimCreateRequest(claimRoute, key, body, fmt.Sprintf("req-%d", position)))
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
		idsSeen[claimIDFromLocation(t, recorder.Header().Get("Location"))] = true
	}
	if len(idsSeen) != 1 {
		t.Fatalf("distinct claim ids = %d, want 1", len(idsSeen))
	}
	if got := claimRowCountByPatient(t, pool, "company-claims-it", "facility-claims-it", patientID); got != 1 {
		t.Fatalf("claim rows = %d, want 1", got)
	}
	for id := range idsSeen {
		claimID := id
		t.Cleanup(func() { deleteClaimByID(t, pool, claimID) })
	}
}

// TestUpdateClaimThroughShell drives the real shell, service, repository, and
// database through the draft read/update cycle: the ETag a GET returns is the
// version a PUT must present, a current version replaces the lines and total,
// and a stale version answers 412 without changing the stored claim.
func TestUpdateClaimThroughShell(t *testing.T) {
	pool := testPool(t)
	mux := integrationClaimMux(t, pool)
	patientID := "party-" + ids.New().New()
	key := "it-" + ids.New().New()

	created := httptest.NewRecorder()
	mux.ServeHTTP(created, claimCreateRequest(claimRoute, key, claimBodyJSON(patientID, 1250000), "req-create"))
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
	}
	location := created.Header().Get("Location")
	claimID := claimIDFromLocation(t, location)
	t.Cleanup(func() { deleteClaimByID(t, pool, claimID) })

	first := httptest.NewRecorder()
	mux.ServeHTTP(first, claimScopedRequest(http.MethodGet, location, "", "", "req-get-v1"))
	if first.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200: %s", first.Code, first.Body.String())
	}
	if got := first.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("get etag = %q, want \"v1\"", got)
	}
	before := decodeClaimResponse(t, first)
	if before.ID != claimID || before.Version != 1 || before.ClaimedMinor != 1250000 || len(before.Lines) != 1 {
		t.Fatalf("first aggregate = %+v", before)
	}

	replacement := claimReplacementBodyJSON(patientID)
	updated := httptest.NewRecorder()
	mux.ServeHTTP(updated, claimScopedRequest(http.MethodPut, location, replacement, `"v1"`, "req-put-v2"))
	if updated.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200: %s", updated.Code, updated.Body.String())
	}
	if got := updated.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("update etag = %q, want \"v2\"", got)
	}
	after := decodeClaimResponse(t, updated)
	if after.Version != 2 || after.ClaimedMinor != 1000000 || len(after.Lines) != 2 {
		t.Fatalf("updated aggregate = %+v", after)
	}
	if after.Lines[0].Code != "K-2-1" || after.Lines[1].Code != "K-2-2" {
		t.Fatalf("updated lines = %+v", after.Lines)
	}

	stale := httptest.NewRecorder()
	mux.ServeHTTP(stale, claimScopedRequest(http.MethodPut, location, claimReplacementBodyJSON(patientID), `"v1"`, "req-put-stale"))
	if stale.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale update status = %d, want 412: %s", stale.Code, stale.Body.String())
	}
	if got := problemCode(t, stale); got != "claims.claim.version_conflict" {
		t.Fatalf("stale update code = %q", got)
	}

	verified := httptest.NewRecorder()
	mux.ServeHTTP(verified, claimScopedRequest(http.MethodGet, location, "", "", "req-get-v2"))
	if verified.Code != http.StatusOK {
		t.Fatalf("verify status = %d, want 200: %s", verified.Code, verified.Body.String())
	}
	if got := verified.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("verify etag = %q, want \"v2\"", got)
	}
	final := decodeClaimResponse(t, verified)
	if final.Version != 2 || final.ClaimedMinor != 1000000 || len(final.Lines) != 2 {
		t.Fatalf("final aggregate = %+v", final)
	}
}

// TestUpdateClaimIfMatchPrecedenceThroughShell pins the HTTP status for the
// three conflict shapes: a stale version answers 412 even when the claim status
// also forbids the update; 409 is only for a current version in a status that
// forbids it.
func TestUpdateClaimIfMatchPrecedenceThroughShell(t *testing.T) {
	pool := testPool(t)
	mux := integrationClaimMux(t, pool)

	create := func(patientID string) (string, string) {
		t.Helper()
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, claimCreateRequest(claimRoute, "it-"+ids.New().New(), claimBodyJSON(patientID, 1250000), "req-create"))
		if recorder.Code != http.StatusCreated {
			t.Fatalf("create status = %d, want 201: %s", recorder.Code, recorder.Body.String())
		}
		location := recorder.Header().Get("Location")
		id := claimIDFromLocation(t, location)
		t.Cleanup(func() { deleteClaimByID(t, pool, id) })
		return id, location
	}
	put := func(location, ifMatch, body, requestID string) *httptest.ResponseRecorder {
		t.Helper()
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, claimScopedRequest(http.MethodPut, location, body, ifMatch, requestID))
		return recorder
	}

	t.Run("draft and stale version is 412", func(t *testing.T) {
		patientID := "party-" + ids.New().New()
		_, location := create(patientID)
		if got := put(location, `"v1"`, claimReplacementBodyJSON(patientID), "req-draft-update").Code; got != http.StatusOK {
			t.Fatalf("update status = %d, want 200", got)
		}
		stale := put(location, `"v1"`, claimReplacementBodyJSON(patientID), "req-draft-stale")
		if stale.Code != http.StatusPreconditionFailed {
			t.Fatalf("status = %d, want 412: %s", stale.Code, stale.Body.String())
		}
		if got := problemCode(t, stale); got != "claims.claim.version_conflict" {
			t.Fatalf("code = %q", got)
		}
	})

	t.Run("submitted and current version is 409", func(t *testing.T) {
		patientID := "party-" + ids.New().New()
		id, location := create(patientID)
		markClaimSubmitted(t, pool, id)
		conflict := put(location, `"v1"`, claimReplacementBodyJSON(patientID), "req-submitted-current")
		if conflict.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409: %s", conflict.Code, conflict.Body.String())
		}
		if got := problemCode(t, conflict); got != "claims.claim.status_conflict" {
			t.Fatalf("code = %q", got)
		}
	})

	t.Run("submitted and stale version is 412", func(t *testing.T) {
		patientID := "party-" + ids.New().New()
		id, location := create(patientID)
		if got := put(location, `"v1"`, claimReplacementBodyJSON(patientID), "req-submitted-update").Code; got != http.StatusOK {
			t.Fatalf("update status = %d, want 200", got)
		}
		markClaimSubmitted(t, pool, id)
		stale := put(location, `"v1"`, claimReplacementBodyJSON(patientID), "req-submitted-stale")
		if stale.Code != http.StatusPreconditionFailed {
			t.Fatalf("status = %d, want 412: %s", stale.Code, stale.Body.String())
		}
		if got := problemCode(t, stale); got != "claims.claim.version_conflict" {
			t.Fatalf("code = %q", got)
		}
	})
}

// TestDiagnosesThroughShell drives the real shell, service, repository, and
// database: the claim ETag guards the diagnosis replacement, the replacement
// bumps the version, and the claim resource stays free of diagnoses.
func TestDiagnosesThroughShell(t *testing.T) {
	pool := testPool(t)
	mux := integrationClaimMux(t, pool)
	patientID := "party-" + ids.New().New()

	created := httptest.NewRecorder()
	mux.ServeHTTP(created, claimCreateRequest(claimRoute, "it-"+ids.New().New(), claimBodyJSON(patientID, 1250000), "req-create"))
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
	}
	location := created.Header().Get("Location")
	claimID := claimIDFromLocation(t, location)
	t.Cleanup(func() { deleteClaimByID(t, pool, claimID) })
	diagnosesURL := location + "/diagnoses"

	before := httptest.NewRecorder()
	mux.ServeHTTP(before, claimScopedRequest(http.MethodGet, location, "", "", "req-get-claim-before"))
	if before.Code != http.StatusOK {
		t.Fatalf("claim get status = %d, want 200: %s", before.Code, before.Body.String())
	}
	if strings.Contains(before.Body.String(), "diagnoses") {
		t.Fatalf("claim resource exposes diagnoses: %s", before.Body.String())
	}

	replaced := httptest.NewRecorder()
	mux.ServeHTTP(replaced, claimScopedRequest(http.MethodPut, diagnosesURL, diagnosisReplacementBodyJSON(), `"v1"`, "req-put-diagnoses"))
	if replaced.Code != http.StatusOK {
		t.Fatalf("replace status = %d, want 200: %s", replaced.Code, replaced.Body.String())
	}
	if got := replaced.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("replace etag = %q, want \"v2\"", got)
	}
	written := decodeDiagnosisSetResponse(t, replaced)
	if written.ClaimID != claimID || written.Version != 2 || len(written.Diagnoses) != 2 {
		t.Fatalf("written set = %+v", written)
	}
	if got := written.Diagnoses[0]; got.Sequence != 1 || got.System != "ICD-10" || got.Code != "A09" || !got.Primary {
		t.Fatalf("first written diagnosis = %+v", got)
	}
	if got := written.Diagnoses[1]; got.Sequence != 2 || got.Code != "E86" || got.Primary {
		t.Fatalf("second written diagnosis = %+v", got)
	}

	read := httptest.NewRecorder()
	mux.ServeHTTP(read, claimScopedRequest(http.MethodGet, diagnosesURL, "", "", "req-get-diagnoses"))
	if read.Code != http.StatusOK {
		t.Fatalf("diagnosis get status = %d, want 200: %s", read.Code, read.Body.String())
	}
	if got := read.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("diagnosis get etag = %q, want \"v2\"", got)
	}
	loaded := decodeDiagnosisSetResponse(t, read)
	if loaded.ClaimID != claimID || loaded.Version != 2 || len(loaded.Diagnoses) != len(written.Diagnoses) {
		t.Fatalf("loaded set = %+v", loaded)
	}
	for index := range written.Diagnoses {
		if loaded.Diagnoses[index] != written.Diagnoses[index] {
			t.Fatalf("diagnosis %d = %+v, want %+v", index, loaded.Diagnoses[index], written.Diagnoses[index])
		}
	}

	after := httptest.NewRecorder()
	mux.ServeHTTP(after, claimScopedRequest(http.MethodGet, location, "", "", "req-get-claim-after"))
	if after.Code != http.StatusOK {
		t.Fatalf("claim after status = %d, want 200: %s", after.Code, after.Body.String())
	}
	if got := after.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("claim after etag = %q, want \"v2\"", got)
	}
	if strings.Contains(after.Body.String(), "diagnoses") {
		t.Fatalf("claim resource exposes diagnoses: %s", after.Body.String())
	}
	claimAfter := decodeClaimResponse(t, after)
	if claimAfter.Version != 2 || claimAfter.ClaimedMinor != 1250000 || len(claimAfter.Lines) != 1 {
		t.Fatalf("claim after diagnosis write = %+v", claimAfter)
	}

	stale := httptest.NewRecorder()
	mux.ServeHTTP(stale, claimScopedRequest(http.MethodPut, diagnosesURL, diagnosisReplacementBodyJSON(), `"v1"`, "req-put-diagnoses-stale"))
	if stale.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale replace status = %d, want 412: %s", stale.Code, stale.Body.String())
	}
	if got := problemCode(t, stale); got != "claims.claim.version_conflict" {
		t.Fatalf("stale replace code = %q", got)
	}

	final := httptest.NewRecorder()
	mux.ServeHTTP(final, claimScopedRequest(http.MethodGet, diagnosesURL, "", "", "req-get-diagnoses-final"))
	finalSet := decodeDiagnosisSetResponse(t, final)
	if finalSet.Version != 2 || len(finalSet.Diagnoses) != 2 {
		t.Fatalf("stale replace changed the set: %+v", finalSet)
	}
}

// createDiagnosedClaim creates a draft claim through the shell and replaces its
// diagnoses, leaving the claim at version 2 with one primary diagnosis.
func createDiagnosedClaim(t *testing.T, pool *postgres.Pool, mux http.Handler, patientID string) (string, string) {
	t.Helper()
	created := httptest.NewRecorder()
	mux.ServeHTTP(created, claimCreateRequest(claimRoute, "it-"+ids.New().New(), claimBodyJSON(patientID, 1250000), "req-create"))
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
	}
	location := created.Header().Get("Location")
	claimID := claimIDFromLocation(t, location)
	t.Cleanup(func() { deleteClaimByID(t, pool, claimID) })

	replaced := httptest.NewRecorder()
	mux.ServeHTTP(replaced, claimScopedRequest(http.MethodPut, location+"/diagnoses", diagnosisReplacementBodyJSON(), `"v1"`, "req-put-diagnoses"))
	if replaced.Code != http.StatusOK {
		t.Fatalf("diagnosis replace status = %d, want 200: %s", replaced.Code, replaced.Body.String())
	}
	if got := replaced.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("diagnosis replace etag = %q, want \"v2\"", got)
	}
	return location, claimID
}

// TestClaimSubmissionLifecycleThroughShell drives draft -> submitted ->
// accepted through the real shell, service, repository, and database: submitted_at
// and decided_at come from the injected clock, a submit replay returns the same
// ETag and no body, and reusing the key with another body is 422.
func TestClaimSubmissionLifecycleThroughShell(t *testing.T) {
	pool := testPool(t)
	mux := integrationClaimMux(t, pool)
	location, _ := createDiagnosedClaim(t, pool, mux, "party-"+ids.New().New())
	submitURL := location + "/submit"
	submitBody := `{"payer_claim_ref":"BPJS-IT-SUBMIT"}`
	submitKey := "it-" + ids.New().New()

	submitted := httptest.NewRecorder()
	mux.ServeHTTP(submitted, claimTransitionRequest(submitURL, submitBody, `"v2"`, submitKey, "req-submit"))
	if submitted.Code != http.StatusOK {
		t.Fatalf("submit status = %d, want 200: %s", submitted.Code, submitted.Body.String())
	}
	if got := submitted.Header().Get("ETag"); got != `"v3"` {
		t.Fatalf("submit etag = %q, want \"v3\"", got)
	}
	if submitted.Body.Len() != 0 {
		t.Fatalf("submit body = %q, want empty", submitted.Body.String())
	}
	if got := submitted.Header().Get("Idempotency-Replayed"); got != "" {
		t.Fatalf("first submit is marked replayed: %q", got)
	}

	afterSubmit := httptest.NewRecorder()
	mux.ServeHTTP(afterSubmit, claimScopedRequest(http.MethodGet, location, "", "", "req-get-submitted"))
	if afterSubmit.Code != http.StatusOK {
		t.Fatalf("get submitted status = %d, want 200: %s", afterSubmit.Code, afterSubmit.Body.String())
	}
	if got := afterSubmit.Header().Get("ETag"); got != `"v3"` {
		t.Fatalf("submitted etag = %q, want \"v3\"", got)
	}
	submittedClaim := decodeClaimResponse(t, afterSubmit)
	if submittedClaim.Status != StatusSubmitted || submittedClaim.Version != 3 {
		t.Fatalf("submitted claim = %+v", submittedClaim)
	}
	if submittedClaim.SubmittedAt == nil || !submittedClaim.SubmittedAt.Equal(integrationInstant()) {
		t.Fatalf("submitted_at = %v, want %v", submittedClaim.SubmittedAt, integrationInstant())
	}
	if submittedClaim.DecidedAt != nil || submittedClaim.ApprovedMinor != nil {
		t.Fatalf("submitted decision fields = %v/%v", submittedClaim.DecidedAt, submittedClaim.ApprovedMinor)
	}
	if submittedClaim.PayerClaimRef != "BPJS-IT-SUBMIT" {
		t.Fatalf("payer claim ref = %q, want BPJS-IT-SUBMIT", submittedClaim.PayerClaimRef)
	}

	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, claimTransitionRequest(submitURL, submitBody, `"v2"`, submitKey, "req-submit-replay"))
	if replay.Code != http.StatusOK {
		t.Fatalf("replay status = %d, want 200: %s", replay.Code, replay.Body.String())
	}
	if got := replay.Header().Get("ETag"); got != `"v3"` {
		t.Fatalf("replay etag = %q, want \"v3\"", got)
	}
	if got := replay.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("Idempotency-Replayed = %q, want true", got)
	}
	if replay.Body.Len() != 0 {
		t.Fatalf("replay body = %q, want empty", replay.Body.String())
	}

	scope := claimIntegrationScope()
	scope.Method = http.MethodPost
	scope.Path = submitURL
	stored, err := idempotency.NewRepository().Find(context.Background(), pool.Querier(), scope, submitKey)
	if err != nil {
		t.Fatalf("find submit idempotency record: %v", err)
	}
	if stored == nil {
		t.Fatal("submit idempotency record not found")
	}
	if len(stored.Response.Body) != 0 || stored.Response.ContentType != "" {
		t.Fatalf("money-class submit stored a body: %+v", stored.Response)
	}
	if stored.Response.Status != http.StatusOK || stored.Response.ETag != `"v3"` || stored.Response.Location != "" {
		t.Fatalf("submit stored response = %+v", stored.Response)
	}

	reused := httptest.NewRecorder()
	mux.ServeHTTP(reused, claimTransitionRequest(submitURL, `{"payer_claim_ref":"BPJS-OTHER"}`, `"v2"`, submitKey, "req-submit-reused"))
	if reused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reused key status = %d, want 422: %s", reused.Code, reused.Body.String())
	}
	if got := problemCode(t, reused); got != "http.idempotency_key_reused" {
		t.Fatalf("reused key code = %q", got)
	}

	decisionKey := "it-" + ids.New().New()
	decided := httptest.NewRecorder()
	mux.ServeHTTP(decided, claimTransitionRequest(location+"/decision",
		`{"decision":"accepted","approved_minor":1200000}`, `"v3"`, decisionKey, "req-decision"))
	if decided.Code != http.StatusOK {
		t.Fatalf("decision status = %d, want 200: %s", decided.Code, decided.Body.String())
	}
	if got := decided.Header().Get("ETag"); got != `"v4"` {
		t.Fatalf("decision etag = %q, want \"v4\"", got)
	}
	if decided.Body.Len() != 0 {
		t.Fatalf("decision body = %q, want empty", decided.Body.String())
	}

	afterDecision := httptest.NewRecorder()
	mux.ServeHTTP(afterDecision, claimScopedRequest(http.MethodGet, location, "", "", "req-get-decided"))
	if afterDecision.Code != http.StatusOK {
		t.Fatalf("get decided status = %d, want 200: %s", afterDecision.Code, afterDecision.Body.String())
	}
	decidedClaim := decodeClaimResponse(t, afterDecision)
	if decidedClaim.Status != StatusAccepted || decidedClaim.Version != 4 {
		t.Fatalf("decided claim = %+v", decidedClaim)
	}
	if decidedClaim.ApprovedMinor == nil || *decidedClaim.ApprovedMinor != 1200000 {
		t.Fatalf("approved = %v, want 1200000", decidedClaim.ApprovedMinor)
	}
	if decidedClaim.DecidedAt == nil || !decidedClaim.DecidedAt.Equal(integrationInstant()) {
		t.Fatalf("decided_at = %v, want %v", decidedClaim.DecidedAt, integrationInstant())
	}
	if decidedClaim.SubmittedAt == nil || !decidedClaim.SubmittedAt.Equal(integrationInstant()) {
		t.Fatalf("submitted_at changed on decision: %v", decidedClaim.SubmittedAt)
	}

	decisionReplay := httptest.NewRecorder()
	mux.ServeHTTP(decisionReplay, claimTransitionRequest(location+"/decision",
		`{"decision":"accepted","approved_minor":1200000}`, `"v3"`, decisionKey, "req-decision-replay"))
	if decisionReplay.Code != http.StatusOK {
		t.Fatalf("decision replay status = %d, want 200: %s", decisionReplay.Code, decisionReplay.Body.String())
	}
	if got := decisionReplay.Header().Get("ETag"); got != `"v4"` {
		t.Fatalf("decision replay etag = %q, want \"v4\"", got)
	}
	if got := decisionReplay.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("decision Idempotency-Replayed = %q, want true", got)
	}

	staleDecision := httptest.NewRecorder()
	mux.ServeHTTP(staleDecision, claimTransitionRequest(location+"/decision",
		`{"decision":"accepted","approved_minor":1200000}`, `"v3"`, "it-"+ids.New().New(), "req-decision-stale"))
	if staleDecision.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale decision status = %d, want 412: %s", staleDecision.Code, staleDecision.Body.String())
	}
	if got := problemCode(t, staleDecision); got != "claims.claim.version_conflict" {
		t.Fatalf("stale decision code = %q", got)
	}
}

// TestSubmitRequiresPrerequisitesThroughShell proves the submit prerequisites
// through the real service: a claim with no primary diagnosis and a draft with a
// zero claimed total are 422 with the declared codes, and neither transitions.
func TestSubmitRequiresPrerequisitesThroughShell(t *testing.T) {
	pool := testPool(t)
	mux := integrationClaimMux(t, pool)

	t.Run("no primary diagnosis", func(t *testing.T) {
		patientID := "party-" + ids.New().New()
		created := httptest.NewRecorder()
		mux.ServeHTTP(created, claimCreateRequest(claimRoute, "it-"+ids.New().New(), claimBodyJSON(patientID, 1250000), "req-create"))
		if created.Code != http.StatusCreated {
			t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
		}
		location := created.Header().Get("Location")
		claimID := claimIDFromLocation(t, location)
		t.Cleanup(func() { deleteClaimByID(t, pool, claimID) })

		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, claimTransitionRequest(location+"/submit", "{}", `"v1"`, "it-"+ids.New().New(), "req-submit-no-diagnosis"))
		if recorder.Code != http.StatusUnprocessableEntity {
			t.Fatalf("submit status = %d, want 422: %s", recorder.Code, recorder.Body.String())
		}
		if got := problemCode(t, recorder); got != "claims.claim.diagnosis_required" {
			t.Fatalf("submit code = %q, want claims.claim.diagnosis_required", got)
		}

		after := httptest.NewRecorder()
		mux.ServeHTTP(after, claimScopedRequest(http.MethodGet, location, "", "", "req-get-after-prerequisite"))
		if after.Code != http.StatusOK {
			t.Fatalf("get status = %d, want 200: %s", after.Code, after.Body.String())
		}
		claim := decodeClaimResponse(t, after)
		if claim.Status != StatusDraft || claim.Version != 1 || claim.SubmittedAt != nil {
			t.Fatalf("rejected submit changed the claim: %+v", claim)
		}
	})

	t.Run("zero claimed total", func(t *testing.T) {
		patientID := "party-" + ids.New().New()
		created := httptest.NewRecorder()
		mux.ServeHTTP(created, claimCreateRequest(claimRoute, "it-"+ids.New().New(), claimBodyJSON(patientID, 0), "req-create"))
		if created.Code != http.StatusCreated {
			t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
		}
		location := created.Header().Get("Location")
		claimID := claimIDFromLocation(t, location)
		t.Cleanup(func() { deleteClaimByID(t, pool, claimID) })

		diagnosed := httptest.NewRecorder()
		mux.ServeHTTP(diagnosed, claimScopedRequest(http.MethodPut, location+"/diagnoses", diagnosisReplacementBodyJSON(), `"v1"`, "req-put-diagnoses"))
		if diagnosed.Code != http.StatusOK {
			t.Fatalf("diagnosis replace status = %d, want 200: %s", diagnosed.Code, diagnosed.Body.String())
		}

		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, claimTransitionRequest(location+"/submit", "{}", `"v2"`, "it-"+ids.New().New(), "req-submit-zero-total"))
		if recorder.Code != http.StatusUnprocessableEntity {
			t.Fatalf("submit status = %d, want 422: %s", recorder.Code, recorder.Body.String())
		}
		if got := problemCode(t, recorder); got != "claims.claim.line_required" {
			t.Fatalf("submit code = %q, want claims.claim.line_required", got)
		}

		after := httptest.NewRecorder()
		mux.ServeHTTP(after, claimScopedRequest(http.MethodGet, location, "", "", "req-get-after-total"))
		if after.Code != http.StatusOK {
			t.Fatalf("get status = %d, want 200: %s", after.Code, after.Body.String())
		}
		claim := decodeClaimResponse(t, after)
		if claim.Status != StatusDraft || claim.Version != 2 || claim.SubmittedAt != nil || claim.ClaimedMinor != 0 {
			t.Fatalf("rejected submit changed the claim: %+v", claim)
		}
	})
}

// TestConcurrentSubmitClaimClaimsOnce runs eight submissions with distinct keys
// and the same current ETag: exactly one wins and the rest are stale
// preconditions, so the claim is submitted once.
func TestConcurrentSubmitClaimClaimsOnce(t *testing.T) {
	pool := testPool(t)
	mux := integrationClaimMux(t, pool)
	location, _ := createDiagnosedClaim(t, pool, mux, "party-"+ids.New().New())
	submitURL := location + "/submit"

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
			mux.ServeHTTP(recorder, claimTransitionRequest(submitURL, "{}", `"v2"`,
				"it-"+ids.New().New(), fmt.Sprintf("req-submit-%d", position)))
			recorders[position] = recorder
		}(position)
	}
	close(start)
	group.Wait()

	succeeded, conflicted := 0, 0
	for position, recorder := range recorders {
		switch recorder.Code {
		case http.StatusOK:
			succeeded++
			if got := recorder.Header().Get("ETag"); got != `"v3"` {
				t.Fatalf("writer %d etag = %q, want \"v3\"", position, got)
			}
		case http.StatusPreconditionFailed:
			conflicted++
			if got := problemCode(t, recorder); got != "claims.claim.version_conflict" {
				t.Fatalf("writer %d code = %q", position, got)
			}
		default:
			t.Fatalf("writer %d status = %d: %s", position, recorder.Code, recorder.Body.String())
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful submits = %d, want 1", succeeded)
	}
	if conflicted != writers-1 {
		t.Fatalf("stale submits = %d, want %d", conflicted, writers-1)
	}

	final := httptest.NewRecorder()
	mux.ServeHTTP(final, claimScopedRequest(http.MethodGet, location, "", "", "req-get-final"))
	if final.Code != http.StatusOK {
		t.Fatalf("final get status = %d, want 200: %s", final.Code, final.Body.String())
	}
	claim := decodeClaimResponse(t, final)
	if claim.Version != 3 || claim.Status != StatusSubmitted {
		t.Fatalf("final claim = %+v", claim)
	}
}

// TestVoidDraftClaimThroughShell voids a draft through the shell: 204 with a new
// ETag and no body, a stable replay, and 412 for a stale version.
func TestVoidDraftClaimThroughShell(t *testing.T) {
	pool := testPool(t)
	mux := integrationClaimMux(t, pool)
	patientID := "party-" + ids.New().New()
	created := httptest.NewRecorder()
	mux.ServeHTTP(created, claimCreateRequest(claimRoute, "it-"+ids.New().New(), claimBodyJSON(patientID, 1250000), "req-create"))
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
	}
	location := created.Header().Get("Location")
	claimID := claimIDFromLocation(t, location)
	t.Cleanup(func() { deleteClaimByID(t, pool, claimID) })
	voidURL := location + "/void"
	voidKey := "it-" + ids.New().New()

	voided := httptest.NewRecorder()
	mux.ServeHTTP(voided, claimTransitionRequest(voidURL, "", `"v1"`, voidKey, "req-void"))
	if voided.Code != http.StatusNoContent {
		t.Fatalf("void status = %d, want 204: %s", voided.Code, voided.Body.String())
	}
	if got := voided.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("void etag = %q, want \"v2\"", got)
	}
	if voided.Body.Len() != 0 {
		t.Fatalf("void body = %q, want empty", voided.Body.String())
	}

	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, claimTransitionRequest(voidURL, "", `"v1"`, voidKey, "req-void-replay"))
	if replay.Code != http.StatusNoContent {
		t.Fatalf("void replay status = %d, want 204: %s", replay.Code, replay.Body.String())
	}
	if got := replay.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("void replay etag = %q, want \"v2\"", got)
	}
	if got := replay.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("void Idempotency-Replayed = %q, want true", got)
	}

	stale := httptest.NewRecorder()
	mux.ServeHTTP(stale, claimTransitionRequest(voidURL, "", `"v1"`, "it-"+ids.New().New(), "req-void-stale"))
	if stale.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale void status = %d, want 412: %s", stale.Code, stale.Body.String())
	}
	if got := problemCode(t, stale); got != "claims.claim.version_conflict" {
		t.Fatalf("stale void code = %q", got)
	}

	after := httptest.NewRecorder()
	mux.ServeHTTP(after, claimScopedRequest(http.MethodGet, location, "", "", "req-get-void"))
	if after.Code != http.StatusOK {
		t.Fatalf("get void status = %d, want 200: %s", after.Code, after.Body.String())
	}
	claim := decodeClaimResponse(t, after)
	if claim.Status != StatusVoid || claim.Version != 2 || claim.SubmittedAt != nil || claim.DecidedAt != nil {
		t.Fatalf("void claim = %+v", claim)
	}
}
