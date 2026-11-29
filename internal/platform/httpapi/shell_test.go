package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/audit"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const shellFingerprintKey = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="

// recordingTransactor records the transaction boundary around the callback the
// shell hands it.
type recordingTransactor struct {
	runs   int
	events *[]string
}

func (t *recordingTransactor) Run(ctx context.Context, _ postgres.Isolation, fn postgres.TxFunc) error {
	t.runs++
	*t.events = append(*t.events, "tx.begin")
	err := fn(ctx, nil)
	*t.events = append(*t.events, "tx.end")
	return err
}

// recordingStore records every store call and serves the claim and read-back
// outcome the test declares.
type recordingStore struct {
	claimed    bool
	claimErr   error
	replayable bool
	response   idempotency.StoredResponse
	keyID      string
	record     idempotency.Record
	completed  idempotency.StoredResponse
	events     *[]string
}

func (s *recordingStore) Claim(_ context.Context, _ postgres.Querier, record idempotency.Record) (bool, error) {
	*s.events = append(*s.events, "claim")
	s.record = record
	return s.claimed, s.claimErr
}

func (s *recordingStore) Find(_ context.Context, _ postgres.Querier, _ idempotency.Scope, _ string) (*idempotency.Found, error) {
	*s.events = append(*s.events, "find")
	found := &idempotency.Found{
		Fingerprint: s.record.Fingerprint,
		KeyID:       s.record.KeyID,
		Replayable:  s.replayable,
		Response:    s.response,
	}
	if s.keyID != "" {
		found.KeyID = s.keyID
	}
	return found, nil
}

func (s *recordingStore) Complete(_ context.Context, _ postgres.Querier, _ string, response idempotency.StoredResponse, _ int) error {
	*s.events = append(*s.events, "complete")
	s.completed = response
	return nil
}

func testIdempotentShell(t *testing.T, tx Transactor, store idempotency.Store) *Shell {
	t.Helper()
	keys, err := idempotency.NewFingerprinter(shellFingerprintKey, true)
	if err != nil {
		t.Fatalf("fingerprinter: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewShell(tx, store, keys, ids.New(), logger, &audit.LogRecorder{Logger: logger})
}

func idempotentShellRequest(method, target, key, body, requestID string) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	ctx := auth.With(request.Context(), auth.Principal{Issuer: "urn:test", Subject: "tester"})
	ctx = tenancy.With(ctx, contracts.TenantScope{CompanyID: "company-1", FacilityID: "facility-1"})
	ctx = WithIdempotencyClass(ctx, contracts.IdempotencyBusiness)
	ctx = WithRequestID(ctx, requestID)
	return request.WithContext(ctx)
}

func recordCommand(events *[]string, result Result, failure error) Command {
	return func(context.Context, postgres.Querier, []byte) (Result, error) {
		*events = append(*events, "command")
		return result, failure
	}
}

func problemCode(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("problem body is not JSON: %v", err)
	}
	return body.Code
}

func assertNoCommandOrComplete(t *testing.T, events []string) {
	t.Helper()
	if slices.Contains(events, "command") {
		t.Fatalf("the command ran on a path that must not reach it: %v", events)
	}
	assertNoComplete(t, events)
}

func assertNoComplete(t *testing.T, events []string) {
	t.Helper()
	if slices.Contains(events, "complete") {
		t.Fatalf("the store completed a record on a path that must not write one: %v", events)
	}
}

// TestIdempotentClaimPrecedesCommandInOneTransaction pins the order the shell
// must keep: one transaction, the claim before the command, completion after
// it, and no store or command call outside the transaction callback.
func TestIdempotentClaimPrecedesCommandInOneTransaction(t *testing.T) {
	var events []string
	store := &recordingStore{claimed: true, events: &events}
	tx := &recordingTransactor{events: &events}
	shell := testIdempotentShell(t, tx, store)

	recorder := httptest.NewRecorder()
	shell.RunIdempotent(recorder,
		idempotentShellRequest(http.MethodPost, "/api/v1/org/companies", "test-key-1234", `{"code":"RS","name":"Rumah Sakit"}`, "req-first"),
		recordCommand(&events, Result{
			Status:   http.StatusCreated,
			Body:     map[string]string{"id": "company-1"},
			Version:  1,
			Location: "/api/v1/org/companies/company-1",
		}, nil))

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	want := []string{"tx.begin", "claim", "command", "complete", "tx.end"}
	if !slices.Equal(events, want) {
		t.Fatalf("call order = %v, want %v", events, want)
	}
	if tx.runs != 1 {
		t.Fatalf("transactions = %d, want 1", tx.runs)
	}
}

func TestIdempotentFailedCommandDoesNotComplete(t *testing.T) {
	var events []string
	store := &recordingStore{claimed: true, events: &events}
	tx := &recordingTransactor{events: &events}
	shell := testIdempotentShell(t, tx, store)

	recorder := httptest.NewRecorder()
	shell.RunIdempotent(recorder,
		idempotentShellRequest(http.MethodPost, "/api/v1/org/companies", "test-key-1234", `{"code":"","name":""}`, "req-failed"),
		recordCommand(&events, Result{}, &TransportError{
			Status: http.StatusUnprocessableEntity,
			Code:   "org.company.code_required",
			Detail: "The company code is required.",
		}))

	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", recorder.Code)
	}
	want := []string{"tx.begin", "claim", "command", "tx.end"}
	if !slices.Equal(events, want) {
		t.Fatalf("call order = %v, want %v", events, want)
	}
	assertNoComplete(t, events)
}

func TestIdempotentReplayReturnsStoredResponseWithoutRunningCommand(t *testing.T) {
	var events []string
	stored := idempotency.StoredResponse{
		Status:      http.StatusCreated,
		Location:    "/api/v1/org/companies/company-1",
		ETag:        `"v1"`,
		ContentType: "application/json",
		Body:        []byte(`{"id":"company-1"}`),
	}
	store := &recordingStore{claimed: false, replayable: true, response: stored, events: &events}
	tx := &recordingTransactor{events: &events}
	shell := testIdempotentShell(t, tx, store)

	recorder := httptest.NewRecorder()
	shell.RunIdempotent(recorder,
		idempotentShellRequest(http.MethodPost, "/api/v1/org/companies", "test-key-1234", `{"code":"RS","name":"Rumah Sakit"}`, "req-replay"),
		recordCommand(&events, Result{}, nil))

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("Idempotency-Replayed = %q, want true", got)
	}
	if got := recorder.Header().Get("X-Request-ID"); got != "req-replay" {
		t.Fatalf("X-Request-ID = %q, want req-replay", got)
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q", got)
	}
	if got := recorder.Body.String(); got != `{"id":"company-1"}` {
		t.Fatalf("replayed body = %q", got)
	}
	want := []string{"tx.begin", "claim", "find", "tx.end"}
	if !slices.Equal(events, want) {
		t.Fatalf("call order = %v, want %v", events, want)
	}
	assertNoCommandOrComplete(t, events)
}

func TestIdempotentExpiredKeyAnswersGone(t *testing.T) {
	var events []string
	store := &recordingStore{claimed: false, replayable: false, events: &events}
	shell := testIdempotentShell(t, &recordingTransactor{events: &events}, store)

	recorder := httptest.NewRecorder()
	shell.RunIdempotent(recorder,
		idempotentShellRequest(http.MethodPost, "/api/v1/org/companies", "test-key-1234", `{"code":"RS","name":"Rumah Sakit"}`, "req-expired"),
		recordCommand(&events, Result{}, nil))

	if recorder.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.idempotency_key_expired" {
		t.Fatalf("code = %q, want http.idempotency_key_expired", got)
	}
	assertNoCommandOrComplete(t, events)
}

func TestIdempotentRotatedFingerprintKeyAnswersGone(t *testing.T) {
	var events []string
	store := &recordingStore{claimed: false, replayable: true, keyID: "rotated-key-id", events: &events}
	shell := testIdempotentShell(t, &recordingTransactor{events: &events}, store)

	recorder := httptest.NewRecorder()
	shell.RunIdempotent(recorder,
		idempotentShellRequest(http.MethodPost, "/api/v1/org/companies", "test-key-1234", `{"code":"RS","name":"Rumah Sakit"}`, "req-rotated"),
		recordCommand(&events, Result{}, nil))

	if recorder.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.idempotency_key_expired" {
		t.Fatalf("code = %q, want http.idempotency_key_expired", got)
	}
	assertNoCommandOrComplete(t, events)
}

func TestIdempotentStatementTimeoutAnswersUnavailable(t *testing.T) {
	var events []string
	store := &recordingStore{claimErr: postgres.ErrStatementTimeout, events: &events}
	shell := testIdempotentShell(t, &recordingTransactor{events: &events}, store)

	recorder := httptest.NewRecorder()
	shell.RunIdempotent(recorder,
		idempotentShellRequest(http.MethodPost, "/api/v1/org/companies", "test-key-1234", `{"code":"RS","name":"Rumah Sakit"}`, "req-timeout"),
		recordCommand(&events, Result{}, nil))

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "request.timeout" {
		t.Fatalf("code = %q, want request.timeout", got)
	}
	if got := recorder.Header().Get("Retry-After"); got != "5" {
		t.Fatalf("Retry-After = %q, want 5", got)
	}
	assertNoCommandOrComplete(t, events)
}

// TestIdempotentLockTimeoutAnswersInProgress keeps a lock wait on the claim
// distinct from a cancelled statement: the first is a conflict to retry shortly,
// the second is an unavailable dependency.
func TestIdempotentLockTimeoutAnswersInProgress(t *testing.T) {
	var events []string
	store := &recordingStore{claimErr: idempotency.ErrClaimBusy, events: &events}
	shell := testIdempotentShell(t, &recordingTransactor{events: &events}, store)

	recorder := httptest.NewRecorder()
	shell.RunIdempotent(recorder,
		idempotentShellRequest(http.MethodPost, "/api/v1/org/companies", "test-key-1234", `{"code":"RS","name":"Rumah Sakit"}`, "req-busy"),
		recordCommand(&events, Result{}, nil))

	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.idempotency_in_progress" {
		t.Fatalf("code = %q, want http.idempotency_in_progress", got)
	}
	if got := recorder.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After = %q, want 1", got)
	}
	assertNoCommandOrComplete(t, events)
}

// TestMoneyClassStoresOnlyStatusAndHeaders pins A4: a money-class command may
// carry a response body, but the replay record keeps only the status, Location,
// and ETag so claim data never enters the idempotency table.
func TestMoneyClassStoresOnlyStatusAndHeaders(t *testing.T) {
	var events []string
	store := &recordingStore{claimed: true, events: &events}
	shell := testIdempotentShell(t, &recordingTransactor{events: &events}, store)

	request := idempotentShellRequest(http.MethodPost, "/api/v1/claims/claims", "test-key-1234", `{}`, "req-money")
	request = request.WithContext(WithIdempotencyClass(request.Context(), contracts.IdempotencyMoney))
	recorder := httptest.NewRecorder()
	shell.RunIdempotent(recorder, request, recordCommand(&events, Result{
		Status:   http.StatusCreated,
		Body:     map[string]string{"id": "claim-1"},
		Version:  1,
		Location: "/api/v1/claims/claims/claim-1",
	}, nil))

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Body.String(); got != "" {
		t.Fatalf("response body = %q, want empty", got)
	}
	if got := recorder.Header().Get("Location"); got != "/api/v1/claims/claims/claim-1" {
		t.Fatalf("location = %q", got)
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if store.completed.Body != nil {
		t.Fatalf("money class stored a body: %q", store.completed.Body)
	}
	if store.completed.ContentType != "" {
		t.Fatalf("money class stored a content type: %q", store.completed.ContentType)
	}
	if store.completed.Location != "/api/v1/claims/claims/claim-1" || store.completed.ETag != `"v1"` {
		t.Fatalf("stored response = %+v", store.completed)
	}
	if store.record.Class != contracts.IdempotencyMoney {
		t.Fatalf("record class = %q, want money", store.record.Class)
	}
}
