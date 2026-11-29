package claims

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/kit/temporal"
	"github.com/ivannau/hygieia-erp/internal/platform/audit"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const testFingerprintKey = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="

const claimRequestBody = `{"patient_party_id":"party-1","payer_code":"BPJS","payer_member_ref":"0001234567890","service_start":"2026-11-01","service_end":"2026-11-03","currency":"IDR","lines":[{"code_system":"INA-CBG","code":"K-1-10-0","amount_minor":1250000,"currency":"IDR","source_ref":"invoice-line-1"}]}`

type stubTx struct{}

func (stubTx) Run(ctx context.Context, _ postgres.Isolation, fn postgres.TxFunc) error {
	return fn(ctx, nil)
}

type stubStore struct {
	claimed bool
	found   *idempotency.Found
}

func (s stubStore) Claim(context.Context, postgres.Querier, idempotency.Record) (bool, error) {
	return s.claimed, nil
}

func (s stubStore) Find(context.Context, postgres.Querier, idempotency.Scope, string) (*idempotency.Found, error) {
	return s.found, nil
}

func (s stubStore) Complete(context.Context, postgres.Querier, string, idempotency.StoredResponse, int) error {
	return nil
}

// testShellWithStore returns a stub shell and the fingerprinter it uses, so a
// replay test can supply a stored record with the request's own fingerprint.
func testShellWithStore(t *testing.T, store idempotency.Store) (*httpapi.Shell, *idempotency.Fingerprinter) {
	t.Helper()
	keys, err := idempotency.NewFingerprinter(testFingerprintKey, true)
	if err != nil {
		t.Fatalf("fingerprinter: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return httpapi.NewShell(stubTx{}, store, keys, ids.New(), logger, &audit.LogRecorder{Logger: logger}), keys
}

func testShell(t *testing.T) *httpapi.Shell {
	t.Helper()
	shell, _ := testShellWithStore(t, stubStore{claimed: true})
	return shell
}

// testScope is the tenant scope the platform would establish for a request.
func testScope() contracts.TenantScope {
	return contracts.TenantScope{CompanyID: "company-1", FacilityID: "facility-1"}
}

// claimRequest builds a request with a tenant scope but no identity.
func claimRequest(method, target, body string) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	ctx := tenancy.With(request.Context(), testScope())
	return request.WithContext(ctx)
}

// idempotentClaimRequest adds the verified principal and the money class the
// route middleware would supply.
func idempotentClaimRequest(method, target, body string) *http.Request {
	request := claimRequest(method, target, body)
	request.Header.Set("Idempotency-Key", "test-key-1234")
	ctx := auth.With(request.Context(), auth.Principal{Issuer: "urn:test", Subject: "tester"})
	ctx = httpapi.WithIdempotencyClass(ctx, contracts.IdempotencyMoney)
	return request.WithContext(ctx)
}

type fakeClaimAPI struct {
	failure error
	claim   *Claim

	createCalls int
	createInput Input

	updateCalls   int
	updateInput   Input
	updateVersion int64

	listItems          []Claim
	listCalls          int
	listLimit          int
	listAfterCreatedAt string
	listAfterID        string
}

func (f *fakeClaimAPI) Create(_ context.Context, _ postgres.Querier, _ contracts.TenantScope, input Input) (*Claim, error) {
	f.createCalls++
	f.createInput = input
	if f.failure != nil {
		return nil, f.failure
	}
	return &Claim{ID: "claim-1", Version: 1, Status: StatusDraft}, nil
}

func (f *fakeClaimAPI) Get(_ context.Context, _ contracts.TenantScope, id string) (*Claim, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	if f.claim != nil {
		return f.claim, nil
	}
	return &Claim{ID: id, Version: 1, Status: StatusDraft}, nil
}

func (f *fakeClaimAPI) List(_ context.Context, _ contracts.TenantScope, limit int, afterCreatedAt, afterID string) ([]Claim, error) {
	f.listCalls++
	f.listLimit = limit
	f.listAfterCreatedAt = afterCreatedAt
	f.listAfterID = afterID
	if f.failure != nil {
		return nil, f.failure
	}
	return f.listItems, nil
}

func (f *fakeClaimAPI) Update(_ context.Context, _ postgres.Querier, _ contracts.TenantScope, id string, version int64, input Input) (*Claim, error) {
	f.updateCalls++
	f.updateVersion = version
	f.updateInput = input
	if f.failure != nil {
		return nil, f.failure
	}
	return &Claim{ID: id, Version: version + 1, Status: StatusDraft}, nil
}

func claimMuxWithShell(t *testing.T, api claimAPI, shell *httpapi.Shell) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	for _, route := range claimRoutes(api, shell) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

func claimMux(t *testing.T, api claimAPI) http.Handler {
	t.Helper()
	return claimMuxWithShell(t, api, testShell(t))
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

func TestCreateClaim(t *testing.T) {
	api := &fakeClaimAPI{}
	recorder := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(recorder, idempotentClaimRequest(http.MethodPost, claimRoute, claimRequestBody))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if got := recorder.Header().Get("Location"); got != claimRoute+"/claim-1" {
		t.Fatalf("location = %q", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("create body = %q, want empty", recorder.Body.String())
	}
	if api.createCalls != 1 {
		t.Fatalf("create calls = %d, want 1", api.createCalls)
	}
	if api.createInput.PatientPartyID != "party-1" || api.createInput.ServiceStart != "2026-11-01" || api.createInput.ServiceEnd != "2026-11-03" {
		t.Fatalf("create input = %+v", api.createInput)
	}
	if len(api.createInput.Lines) != 1 || api.createInput.Lines[0].AmountMinor != 1250000 || api.createInput.Lines[0].SourceRef != "invoice-line-1" {
		t.Fatalf("create lines = %+v", api.createInput.Lines)
	}
}

func TestCreateClaimRequiresIdempotencyKey(t *testing.T) {
	api := &fakeClaimAPI{}
	request := idempotentClaimRequest(http.MethodPost, claimRoute, claimRequestBody)
	request.Header.Del("Idempotency-Key")
	recorder := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.idempotency_key_invalid" {
		t.Fatalf("code = %q", got)
	}
	if api.createCalls != 0 {
		t.Fatalf("create calls = %d, want 0", api.createCalls)
	}
}

func TestCreateClaimRejectsQueryString(t *testing.T) {
	api := &fakeClaimAPI{}
	recorder := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(recorder, idempotentClaimRequest(http.MethodPost, claimRoute+"?debug=1", claimRequestBody))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.query_not_allowed" {
		t.Fatalf("code = %q", got)
	}
}

func TestCreateClaimRejectsServerOwnedField(t *testing.T) {
	api := &fakeClaimAPI{}
	body := `{"patient_party_id":"party-1","payer_code":"BPJS","service_start":"2026-11-01","service_end":"2026-11-03","currency":"IDR","status":"submitted","lines":[]}`
	recorder := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(recorder, idempotentClaimRequest(http.MethodPost, claimRoute, body))
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.field_unknown" {
		t.Fatalf("code = %q", got)
	}
	if api.createCalls != 0 {
		t.Fatalf("create calls = %d, want 0", api.createCalls)
	}
}

func TestGetClaim(t *testing.T) {
	api := &fakeClaimAPI{claim: &Claim{
		ID:             "claim-1",
		Version:        2,
		CompanyID:      "company-1",
		FacilityID:     "facility-1",
		PatientPartyID: "party-1",
		PayerCode:      "BPJS",
		ServiceStart:   temporal.Date{Year: 2026, Month: 11, Day: 1},
		ServiceEnd:     temporal.Date{Year: 2026, Month: 11, Day: 3},
		Currency:       "IDR",
		ClaimedMinor:   1500000,
		Status:         StatusDraft,
		CreatedAt:      time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
		UpdatedAt:      time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
		Lines: []ClaimLine{
			{ID: "line-1", LineNo: 1, CodeSystem: "INA-CBG", Code: "K-1-10-0", AmountMinor: 1250000, Currency: "IDR"},
			{ID: "line-2", LineNo: 2, CodeSystem: "INA-CBG", Code: "K-1-10-1", AmountMinor: 250000, Currency: "IDR"},
		},
	}}
	recorder := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(recorder, claimRequest(http.MethodGet, claimRoute+"/claim-1", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("etag = %q, want \"v2\"", got)
	}
	var body struct {
		ID           string          `json:"id"`
		Version      int64           `json:"version"`
		Status       Status          `json:"status"`
		ServiceStart string          `json:"service_start"`
		ClaimedMinor int64           `json:"claimed_minor"`
		Lines        []claimLineBody `json:"lines"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.ID != "claim-1" || body.Version != 2 || body.Status != StatusDraft {
		t.Fatalf("body = %+v", body)
	}
	if body.ServiceStart != "2026-11-01" || body.ClaimedMinor != 1500000 || len(body.Lines) != 2 {
		t.Fatalf("body = %+v", body)
	}
	if body.Lines[1].LineNo != 2 || body.Lines[1].AmountMinor != 250000 {
		t.Fatalf("lines = %+v", body.Lines)
	}
	if strings.Contains(recorder.Body.String(), "diagnoses") {
		t.Fatalf("aggregate exposes diagnoses: %s", recorder.Body.String())
	}
}

func TestGetClaimNotFound(t *testing.T) {
	recorder := httptest.NewRecorder()
	claimMux(t, &fakeClaimAPI{failure: ErrNotFound}).ServeHTTP(recorder, claimRequest(http.MethodGet, claimRoute+"/missing", ""))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "claims.claim.not_found" {
		t.Fatalf("code = %q", got)
	}
}

func TestCreateClaimReplayReturnsStoredResponse(t *testing.T) {
	store := &stubStore{}
	shell, keys := testShellWithStore(t, store)
	fingerprint := keys.Fingerprint(idempotency.Scope{
		Company:  "company-1",
		Facility: "facility-1",
		Issuer:   "urn:test",
		Subject:  "tester",
		Method:   http.MethodPost,
		Path:     claimRoute,
	}, []byte(claimRequestBody))
	store.found = &idempotency.Found{
		Fingerprint: fingerprint,
		KeyID:       keys.KeyID(),
		Replayable:  true,
		Response: idempotency.StoredResponse{
			Status:   http.StatusCreated,
			Location: claimRoute + "/claim-1",
			ETag:     `"v1"`,
		},
	}
	api := &fakeClaimAPI{}
	recorder := httptest.NewRecorder()
	claimMuxWithShell(t, api, shell).ServeHTTP(recorder,
		idempotentClaimRequest(http.MethodPost, claimRoute, claimRequestBody))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Location"); got != claimRoute+"/claim-1" {
		t.Fatalf("location = %q", got)
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if got := recorder.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("Idempotency-Replayed = %q, want true", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("replay body = %q, want empty", recorder.Body.String())
	}
	if api.createCalls != 0 {
		t.Fatalf("create calls = %d, want 0 on a replay", api.createCalls)
	}
}

func TestListClaims(t *testing.T) {
	created := time.Date(2026, 11, 29, 10, 0, 0, 123456789, time.UTC)
	api := &fakeClaimAPI{listItems: []Claim{
		{ID: "claim-3", Version: 1, Status: StatusDraft, CreatedAt: created.Add(2 * time.Minute), UpdatedAt: created.Add(2 * time.Minute)},
		{ID: "claim-2", Version: 1, Status: StatusDraft, CreatedAt: created.Add(time.Minute), UpdatedAt: created.Add(time.Minute)},
		{ID: "claim-1", Version: 1, Status: StatusDraft, CreatedAt: created, UpdatedAt: created},
	}}
	recorder := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(recorder, claimRequest(http.MethodGet, claimRoute+"?limit=2", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if api.listLimit != 3 {
		t.Fatalf("list limit = %d, want 3", api.listLimit)
	}
	var collection struct {
		Items      []claimSummaryBody `json:"items"`
		NextCursor *string            `json:"next_cursor"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &collection); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if len(collection.Items) != 2 || collection.NextCursor == nil {
		t.Fatalf("collection = %+v", collection)
	}
	var raw struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &raw); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if len(raw.Items) > 0 {
		if _, exists := raw.Items[0]["lines"]; exists {
			t.Fatalf("list item carries a lines member: %v", raw.Items[0])
		}
	}
	afterCreatedAt, afterID, err := httpapi.DecodeCursor(claimRoute, *collection.NextCursor)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	if afterID != "claim-2" {
		t.Fatalf("cursor id = %q, want claim-2", afterID)
	}
	if afterCreatedAt != created.Add(time.Minute).Format(time.RFC3339Nano) {
		t.Fatalf("cursor key = %q", afterCreatedAt)
	}

	next := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(next, claimRequest(http.MethodGet, claimRoute+"?limit=2&cursor="+*collection.NextCursor, ""))
	if next.Code != http.StatusOK {
		t.Fatalf("next status = %d, want 200: %s", next.Code, next.Body.String())
	}
	if api.listAfterCreatedAt != afterCreatedAt || api.listAfterID != "claim-2" {
		t.Fatalf("list after = %q/%q", api.listAfterCreatedAt, api.listAfterID)
	}
}

func TestUpdateClaimRequiresIfMatch(t *testing.T) {
	api := &fakeClaimAPI{}
	recorder := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(recorder, claimRequest(http.MethodPut, claimRoute+"/claim-1", claimRequestBody))
	if recorder.Code != http.StatusPreconditionRequired {
		t.Fatalf("status = %d, want 428: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.precondition_required" {
		t.Fatalf("code = %q", got)
	}
	if api.updateCalls != 0 {
		t.Fatalf("update calls = %d, want 0", api.updateCalls)
	}
}

func TestUpdateClaimRejectsMalformedIfMatch(t *testing.T) {
	api := &fakeClaimAPI{}
	request := claimRequest(http.MethodPut, claimRoute+"/claim-1", claimRequestBody)
	request.Header.Set("If-Match", `"v0"`)
	recorder := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.precondition_invalid" {
		t.Fatalf("code = %q", got)
	}
}

func TestUpdateClaimConflict(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "stale version", err: ErrVersionConflict, status: http.StatusPreconditionFailed, code: "claims.claim.version_conflict"},
		{name: "not draft", err: ErrStatusConflict, status: http.StatusConflict, code: "claims.claim.status_conflict"},
		{name: "absent", err: ErrNotFound, status: http.StatusNotFound, code: "claims.claim.not_found"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := claimRequest(http.MethodPut, claimRoute+"/claim-1", claimRequestBody)
			request.Header.Set("If-Match", `"v3"`)
			recorder := httptest.NewRecorder()
			claimMux(t, &fakeClaimAPI{failure: test.err}).ServeHTTP(recorder, request)
			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, test.status, recorder.Body.String())
			}
			if got := problemCode(t, recorder); got != test.code {
				t.Fatalf("code = %q, want %q", got, test.code)
			}
		})
	}
}

func TestUpdateClaimSendsParsedBodyAndVersion(t *testing.T) {
	api := &fakeClaimAPI{}
	request := claimRequest(http.MethodPut, claimRoute+"/claim-1", claimRequestBody)
	request.Header.Set("If-Match", `"v3"`)
	recorder := httptest.NewRecorder()
	claimMux(t, api).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v4"` {
		t.Fatalf("etag = %q, want \"v4\"", got)
	}
	if api.updateVersion != 3 {
		t.Fatalf("version = %d, want 3", api.updateVersion)
	}
	if api.updateInput.PatientPartyID != "party-1" || api.updateInput.PayerMemberRef != "0001234567890" {
		t.Fatalf("input = %+v", api.updateInput)
	}
	if api.updateInput.ServiceStart != "2026-11-01" || api.updateInput.Currency != "IDR" {
		t.Fatalf("input = %+v", api.updateInput)
	}
	if len(api.updateInput.Lines) != 1 || api.updateInput.Lines[0].Code != "K-1-10-0" {
		t.Fatalf("lines = %+v", api.updateInput.Lines)
	}
	var body struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
		Status  Status `json:"status"`
		Lines   []any  `json:"lines"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.ID != "claim-1" || body.Version != 4 || body.Status != StatusDraft || body.Lines == nil {
		t.Fatalf("body = %+v", body)
	}
}

func TestHandlersRequireTenantScope(t *testing.T) {
	tests := []struct {
		name   string
		method string
		target string
	}{
		{name: "create", method: http.MethodPost, target: claimRoute},
		{name: "list", method: http.MethodGet, target: claimRoute},
		{name: "get", method: http.MethodGet, target: claimRoute + "/claim-1"},
		{name: "update", method: http.MethodPut, target: claimRoute + "/claim-1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.target, strings.NewReader(claimRequestBody))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Idempotency-Key", "test-key-1234")
			request.Header.Set("If-Match", `"v1"`)
			recorder := httptest.NewRecorder()
			claimMux(t, &fakeClaimAPI{}).ServeHTTP(recorder, request)
			if recorder.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", recorder.Code, recorder.Body.String())
			}
			if got := problemCode(t, recorder); got != "tenant.scope_missing" {
				t.Fatalf("code = %q", got)
			}
		})
	}
}
