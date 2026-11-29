package billing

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
	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/audit"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

const testFingerprintKey = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="

const invoiceRequestBody = `{"payer_code":"BPJS","encounter_ref":"enc-1","currency":"IDR","lines":[{"charge_id":"charge-1","amount_minor":1250000,"currency":"IDR"},{"charge_id":"charge-2","amount_minor":250000,"currency":"IDR"}]}`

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

// recordingStore records the responses the shell completes, so a test can prove
// a money-class transition stores no body and no content type.
type recordingStore struct {
	stubStore
	completed []idempotency.StoredResponse
}

func (s *recordingStore) Complete(_ context.Context, _ postgres.Querier, _ string, response idempotency.StoredResponse, _ int) error {
	s.completed = append(s.completed, response)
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

// invoiceRequest builds a request with a tenant scope but no identity.
func invoiceRequest(method, target, body string) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	ctx := tenancy.With(request.Context(), testScope())
	return request.WithContext(ctx)
}

// idempotentInvoiceRequest adds the verified principal and the money class the
// route middleware would supply.
func idempotentInvoiceRequest(method, target, body string) *http.Request {
	request := invoiceRequest(method, target, body)
	request.Header.Set("Idempotency-Key", "test-key-1234")
	ctx := auth.With(request.Context(), auth.Principal{Issuer: "urn:test", Subject: "tester"})
	ctx = httpapi.WithIdempotencyClass(ctx, contracts.IdempotencyMoney)
	return request.WithContext(ctx)
}

// transitionRequest builds a money-class POST with If-Match when one is given.
func transitionRequest(target, body, ifMatch string) *http.Request {
	request := idempotentInvoiceRequest(http.MethodPost, target, body)
	if ifMatch != "" {
		request.Header.Set("If-Match", ifMatch)
	}
	return request
}

type fakeInvoiceAPI struct {
	failure error
	invoice *Invoice

	createCalls int
	createInput Input

	updateCalls   int
	updateInput   Input
	updateVersion int64

	listItems          []Invoice
	listCalls          int
	listLimit          int
	listAfterCreatedAt string
	listAfterID        string

	issueCalls   int
	issueVersion int64

	voidCalls   int
	voidVersion int64
}

func (f *fakeInvoiceAPI) Create(_ context.Context, _ postgres.Querier, _ contracts.TenantScope, input Input) (*Invoice, error) {
	f.createCalls++
	f.createInput = input
	if f.failure != nil {
		return nil, f.failure
	}
	return &Invoice{ID: "invoice-1", Version: 1, Status: StatusDraft}, nil
}

func (f *fakeInvoiceAPI) Get(_ context.Context, _ contracts.TenantScope, id string) (*Invoice, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	if f.invoice != nil {
		return f.invoice, nil
	}
	return &Invoice{ID: id, Version: 1, Status: StatusDraft}, nil
}

func (f *fakeInvoiceAPI) List(_ context.Context, _ contracts.TenantScope, limit int, afterCreatedAt, afterID string) ([]Invoice, error) {
	f.listCalls++
	f.listLimit = limit
	f.listAfterCreatedAt = afterCreatedAt
	f.listAfterID = afterID
	if f.failure != nil {
		return nil, f.failure
	}
	return f.listItems, nil
}

func (f *fakeInvoiceAPI) Update(_ context.Context, _ postgres.Querier, _ contracts.TenantScope, id string, version int64, input Input) (*Invoice, error) {
	f.updateCalls++
	f.updateVersion = version
	f.updateInput = input
	if f.failure != nil {
		return nil, f.failure
	}
	return &Invoice{
		ID:      id,
		Version: version + 1,
		Status:  StatusDraft,
		Lines: []InvoiceLine{
			{ID: "line-1", ChargeID: "charge-1", AmountMinor: 1250000, Currency: "IDR"},
		},
	}, nil
}

func (f *fakeInvoiceAPI) Issue(_ context.Context, _ postgres.Querier, _ contracts.TenantScope, _ string, version int64) (int64, error) {
	f.issueCalls++
	f.issueVersion = version
	if f.failure != nil {
		return 0, f.failure
	}
	return version + 1, nil
}

func (f *fakeInvoiceAPI) Void(_ context.Context, _ postgres.Querier, _ contracts.TenantScope, _ string, version int64) (int64, error) {
	f.voidCalls++
	f.voidVersion = version
	if f.failure != nil {
		return 0, f.failure
	}
	return version + 1, nil
}

func invoiceMuxWithShell(t *testing.T, api invoiceAPI, shell *httpapi.Shell) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	for _, route := range invoiceRoutes(api, shell) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

func invoiceMux(t *testing.T, api invoiceAPI) http.Handler {
	t.Helper()
	return invoiceMuxWithShell(t, api, testShell(t))
}

// TestInvoiceRouteContract pins every invoice route's permission and
// idempotency metadata, so a permission or class typo cannot pass verification.
func TestInvoiceRouteContract(t *testing.T) {
	type contract struct {
		permission  string
		idempotency contracts.IdempotencyClass
	}
	want := map[string]contract{
		http.MethodGet + " " + invoiceRoute:                  {permission: "billing.invoice.read", idempotency: contracts.IdempotencyNone},
		http.MethodPost + " " + invoiceRoute:                 {permission: "billing.invoice.write", idempotency: contracts.IdempotencyMoney},
		http.MethodGet + " " + invoiceRoute + "/{id}":        {permission: "billing.invoice.read", idempotency: contracts.IdempotencyNone},
		http.MethodPut + " " + invoiceRoute + "/{id}":        {permission: "billing.invoice.write", idempotency: contracts.IdempotencyNone},
		http.MethodPost + " " + invoiceRoute + "/{id}/issue": {permission: "billing.invoice.issue", idempotency: contracts.IdempotencyMoney},
		http.MethodPost + " " + invoiceRoute + "/{id}/void":  {permission: "billing.invoice.write", idempotency: contracts.IdempotencyMoney},
	}
	routes := invoiceRoutes(&fakeInvoiceAPI{}, testShell(t))
	if len(routes) != len(want) {
		t.Fatalf("routes = %d, want %d", len(routes), len(want))
	}
	for _, route := range routes {
		key := route.Method + " " + route.Pattern
		expected, ok := want[key]
		if !ok {
			t.Errorf("unexpected route %s", key)
			continue
		}
		if route.Permission != expected.permission {
			t.Errorf("%s permission = %q, want %q", key, route.Permission, expected.permission)
		}
		if route.Idempotency != expected.idempotency {
			t.Errorf("%s idempotency = %q, want %q", key, route.Idempotency, expected.idempotency)
		}
		delete(want, key)
	}
	for key := range want {
		t.Errorf("missing route %s", key)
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

// problemFields returns the field failures of a problem document.
func problemFields(t *testing.T, recorder *httptest.ResponseRecorder) []errs.Field {
	t.Helper()
	var body struct {
		Errors []struct {
			Pointer string `json:"pointer"`
			Code    string `json:"code"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("problem body is not JSON: %v", err)
	}
	fields := make([]errs.Field, 0, len(body.Errors))
	for _, field := range body.Errors {
		fields = append(fields, errs.Field{Pointer: field.Pointer, Code: field.Code})
	}
	return fields
}

func TestCreateInvoice(t *testing.T) {
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, idempotentInvoiceRequest(http.MethodPost, invoiceRoute, invoiceRequestBody))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if got := recorder.Header().Get("Location"); got != invoiceRoute+"/invoice-1" {
		t.Fatalf("location = %q", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("create body = %q, want empty", recorder.Body.String())
	}
	if api.createCalls != 1 {
		t.Fatalf("create calls = %d, want 1", api.createCalls)
	}
	input := api.createInput
	if input.PayerCode != "BPJS" || input.EncounterRef != "enc-1" || input.Currency != "IDR" {
		t.Fatalf("create input = %+v", input)
	}
	if len(input.Lines) != 2 || input.Lines[0].ChargeID != "charge-1" || input.Lines[1].AmountMinor != 250000 {
		t.Fatalf("create lines = %+v", input.Lines)
	}
}

func TestCreateInvoiceRequiresIdempotencyKey(t *testing.T) {
	api := &fakeInvoiceAPI{}
	request := idempotentInvoiceRequest(http.MethodPost, invoiceRoute, invoiceRequestBody)
	request.Header.Del("Idempotency-Key")
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, request)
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

func TestCreateInvoiceRejectsQueryString(t *testing.T) {
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, idempotentInvoiceRequest(http.MethodPost, invoiceRoute+"?debug=1", invoiceRequestBody))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.query_not_allowed" {
		t.Fatalf("code = %q", got)
	}
}

func TestCreateInvoiceRejectsServerOwnedField(t *testing.T) {
	api := &fakeInvoiceAPI{}
	body := `{"payer_code":"BPJS","currency":"IDR","status":"issued","lines":[]}`
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, idempotentInvoiceRequest(http.MethodPost, invoiceRoute, body))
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

func TestCreateInvoiceReportsValidation(t *testing.T) {
	invoice := invoiceFixture()
	invoice.Lines[0].AmountMinor = -1
	validation := ValidateInvoice(invoice)
	if validation == nil {
		t.Fatal("the fixture must be invalid")
	}
	recorder := httptest.NewRecorder()
	invoiceMux(t, &fakeInvoiceAPI{failure: validation}).ServeHTTP(recorder,
		idempotentInvoiceRequest(http.MethodPost, invoiceRoute, invoiceRequestBody))
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "billing.invoice.validation_failed" {
		t.Fatalf("code = %q", got)
	}
	fields := problemFields(t, recorder)
	want := errs.Field{Pointer: "/lines/0/amount_minor", Code: "billing.invoice.amount_invalid"}
	if len(fields) != 1 || fields[0] != want {
		t.Fatalf("fields = %+v, want %+v", fields, want)
	}
}

func TestGetInvoice(t *testing.T) {
	api := &fakeInvoiceAPI{invoice: &Invoice{
		ID:           "invoice-1",
		Version:      2,
		CompanyID:    "company-1",
		FacilityID:   "facility-1",
		EncounterRef: "enc-1",
		PayerCode:    "BPJS",
		Status:       StatusIssued,
		Currency:     "IDR",
		TotalMinor:   1500000,
		CreatedAt:    time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
		Lines: []InvoiceLine{
			{ID: "line-1", InvoiceID: "invoice-1", ChargeID: "charge-1", AmountMinor: 1250000, Currency: "IDR"},
			{ID: "line-2", InvoiceID: "invoice-1", ChargeID: "charge-2", AmountMinor: 250000, Currency: "IDR"},
		},
	}}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, invoiceRequest(http.MethodGet, invoiceRoute+"/invoice-1", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("etag = %q, want \"v2\"", got)
	}
	var body struct {
		ID           string            `json:"id"`
		Version      int64             `json:"version"`
		Status       Status            `json:"status"`
		EncounterRef string            `json:"encounter_ref"`
		TotalMinor   int64             `json:"total_minor"`
		IssuedAt     *time.Time        `json:"issued_at"`
		Lines        []invoiceLineBody `json:"lines"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.ID != "invoice-1" || body.Version != 2 || body.Status != StatusIssued {
		t.Fatalf("body = %+v", body)
	}
	if body.EncounterRef != "enc-1" || body.TotalMinor != 1500000 || body.IssuedAt != nil {
		t.Fatalf("body = %+v", body)
	}
	if len(body.Lines) != 2 || body.Lines[1].ChargeID != "charge-2" || body.Lines[1].AmountMinor != 250000 {
		t.Fatalf("lines = %+v", body.Lines)
	}
	if strings.Contains(recorder.Body.String(), "updated_at") {
		t.Fatalf("aggregate exposes an updated_at member the schema does not have: %s", recorder.Body.String())
	}
}

func TestGetInvoiceNotFound(t *testing.T) {
	recorder := httptest.NewRecorder()
	invoiceMux(t, &fakeInvoiceAPI{failure: ErrNotFound}).ServeHTTP(recorder, invoiceRequest(http.MethodGet, invoiceRoute+"/missing", ""))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "billing.invoice.not_found" {
		t.Fatalf("code = %q", got)
	}
}

func TestListInvoices(t *testing.T) {
	created := time.Date(2026, 11, 29, 10, 0, 0, 123456789, time.UTC)
	api := &fakeInvoiceAPI{listItems: []Invoice{
		{ID: "invoice-3", Version: 1, Status: StatusDraft, TotalMinor: 300, CreatedAt: created.Add(2 * time.Minute)},
		{ID: "invoice-2", Version: 1, Status: StatusDraft, TotalMinor: 200, CreatedAt: created.Add(time.Minute)},
		{ID: "invoice-1", Version: 1, Status: StatusDraft, TotalMinor: 100, CreatedAt: created},
	}}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, invoiceRequest(http.MethodGet, invoiceRoute+"?limit=2", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if api.listLimit != 3 {
		t.Fatalf("list limit = %d, want 3", api.listLimit)
	}
	var collection struct {
		Items      []invoiceSummaryBody `json:"items"`
		NextCursor *string              `json:"next_cursor"`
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
	if len(raw.Items) != 2 {
		t.Fatalf("raw items = %d, want 2", len(raw.Items))
	}
	if _, exists := raw.Items[0]["lines"]; exists {
		t.Fatalf("list item carries a lines member: %v", raw.Items[0])
	}
	afterCreatedAt, afterID, err := httpapi.DecodeCursor(invoiceRoute, *collection.NextCursor)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	if afterID != "invoice-2" {
		t.Fatalf("cursor id = %q, want invoice-2", afterID)
	}
	if afterCreatedAt != created.Add(time.Minute).Format(time.RFC3339Nano) {
		t.Fatalf("cursor key = %q", afterCreatedAt)
	}

	next := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(next, invoiceRequest(http.MethodGet, invoiceRoute+"?limit=2&cursor="+*collection.NextCursor, ""))
	if next.Code != http.StatusOK {
		t.Fatalf("next status = %d, want 200: %s", next.Code, next.Body.String())
	}
	if api.listAfterCreatedAt != afterCreatedAt || api.listAfterID != "invoice-2" {
		t.Fatalf("list after = %q/%q", api.listAfterCreatedAt, api.listAfterID)
	}
}

func TestUpdateInvoiceRequiresIfMatch(t *testing.T) {
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, invoiceRequest(http.MethodPut, invoiceRoute+"/invoice-1", invoiceRequestBody))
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

func TestUpdateInvoiceRejectsMalformedIfMatch(t *testing.T) {
	api := &fakeInvoiceAPI{}
	request := invoiceRequest(http.MethodPut, invoiceRoute+"/invoice-1", invoiceRequestBody)
	request.Header.Set("If-Match", `"v0"`)
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.precondition_invalid" {
		t.Fatalf("code = %q", got)
	}
}

func TestUpdateInvoiceRejectsMalformedBody(t *testing.T) {
	api := &fakeInvoiceAPI{}
	request := invoiceRequest(http.MethodPut, invoiceRoute+"/invoice-1", `{"payer_code":`)
	request.Header.Set("If-Match", `"v1"`)
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.body_invalid" {
		t.Fatalf("code = %q", got)
	}
	if api.updateCalls != 0 {
		t.Fatalf("update calls = %d, want 0", api.updateCalls)
	}
}

func TestUpdateInvoiceConflict(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "stale version", err: ErrVersionConflict, status: http.StatusPreconditionFailed, code: "billing.invoice.version_conflict"},
		{name: "not draft", err: ErrStatusConflict, status: http.StatusConflict, code: "billing.invoice.status_conflict"},
		{name: "absent", err: ErrNotFound, status: http.StatusNotFound, code: "billing.invoice.not_found"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := invoiceRequest(http.MethodPut, invoiceRoute+"/invoice-1", invoiceRequestBody)
			request.Header.Set("If-Match", `"v3"`)
			recorder := httptest.NewRecorder()
			invoiceMux(t, &fakeInvoiceAPI{failure: test.err}).ServeHTTP(recorder, request)
			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, test.status, recorder.Body.String())
			}
			if got := problemCode(t, recorder); got != test.code {
				t.Fatalf("code = %q, want %q", got, test.code)
			}
		})
	}
}

func TestUpdateInvoiceSendsParsedBodyAndVersion(t *testing.T) {
	api := &fakeInvoiceAPI{}
	request := invoiceRequest(http.MethodPut, invoiceRoute+"/invoice-1", invoiceRequestBody)
	request.Header.Set("If-Match", `"v3"`)
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v4"` {
		t.Fatalf("etag = %q, want \"v4\"", got)
	}
	if api.updateVersion != 3 {
		t.Fatalf("version = %d, want 3", api.updateVersion)
	}
	if api.updateInput.PayerCode != "BPJS" || api.updateInput.EncounterRef != "enc-1" || api.updateInput.Currency != "IDR" {
		t.Fatalf("input = %+v", api.updateInput)
	}
	if len(api.updateInput.Lines) != 2 || api.updateInput.Lines[0].ChargeID != "charge-1" {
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
	if body.ID != "invoice-1" || body.Version != 4 || body.Status != StatusDraft || body.Lines == nil {
		t.Fatalf("body = %+v", body)
	}
}

func TestIssueInvoice(t *testing.T) {
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, transitionRequest(invoiceRoute+"/invoice-1/issue", "", `"v2"`))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v3"` {
		t.Fatalf("etag = %q, want \"v3\"", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("issue body = %q, want empty", recorder.Body.String())
	}
	if api.issueCalls != 1 || api.issueVersion != 2 {
		t.Fatalf("issue call = %d version %d", api.issueCalls, api.issueVersion)
	}
}

func TestIssueInvoiceRequiresIfMatch(t *testing.T) {
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, transitionRequest(invoiceRoute+"/invoice-1/issue", "", ""))
	if recorder.Code != http.StatusPreconditionRequired {
		t.Fatalf("status = %d, want 428: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.precondition_required" {
		t.Fatalf("code = %q", got)
	}
	if api.issueCalls != 0 {
		t.Fatalf("issue calls = %d, want 0", api.issueCalls)
	}
}

func TestIssueInvoiceRejectsMalformedIfMatch(t *testing.T) {
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, transitionRequest(invoiceRoute+"/invoice-1/issue", "", `"v0"`))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.precondition_invalid" {
		t.Fatalf("code = %q", got)
	}
}

func TestIssueInvoiceConflict(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "stale version", err: ErrVersionConflict, status: http.StatusPreconditionFailed, code: "billing.invoice.version_conflict"},
		{name: "not draft", err: ErrStatusConflict, status: http.StatusConflict, code: "billing.invoice.status_conflict"},
		{name: "absent", err: ErrNotFound, status: http.StatusNotFound, code: "billing.invoice.not_found"},
		{name: "zero total", err: ErrLineRequired, status: http.StatusUnprocessableEntity, code: "billing.invoice.line_required"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			invoiceMux(t, &fakeInvoiceAPI{failure: test.err}).ServeHTTP(recorder,
				transitionRequest(invoiceRoute+"/invoice-1/issue", "", `"v2"`))
			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, test.status, recorder.Body.String())
			}
			if got := problemCode(t, recorder); got != test.code {
				t.Fatalf("code = %q, want %q", got, test.code)
			}
		})
	}
}

func TestVoidInvoice(t *testing.T) {
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, transitionRequest(invoiceRoute+"/invoice-1/void", "", `"v3"`))
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v4"` {
		t.Fatalf("etag = %q, want \"v4\"", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("void body = %q, want empty", recorder.Body.String())
	}
	if api.voidCalls != 1 || api.voidVersion != 3 {
		t.Fatalf("void call = %d version %d", api.voidCalls, api.voidVersion)
	}
}

func TestVoidInvoiceRequiresIfMatch(t *testing.T) {
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, transitionRequest(invoiceRoute+"/invoice-1/void", "", ""))
	if recorder.Code != http.StatusPreconditionRequired {
		t.Fatalf("status = %d, want 428: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.precondition_required" {
		t.Fatalf("code = %q", got)
	}
	if api.voidCalls != 0 {
		t.Fatalf("void calls = %d, want 0", api.voidCalls)
	}
}

func TestVoidInvoiceRejectsMalformedIfMatch(t *testing.T) {
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMux(t, api).ServeHTTP(recorder, transitionRequest(invoiceRoute+"/invoice-1/void", "", `"v0"`))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "http.precondition_invalid" {
		t.Fatalf("code = %q", got)
	}
}

func TestVoidInvoiceConflict(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "stale version", err: ErrVersionConflict, status: http.StatusPreconditionFailed, code: "billing.invoice.version_conflict"},
		{name: "paid", err: ErrStatusConflict, status: http.StatusConflict, code: "billing.invoice.status_conflict"},
		{name: "absent", err: ErrNotFound, status: http.StatusNotFound, code: "billing.invoice.not_found"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			invoiceMux(t, &fakeInvoiceAPI{failure: test.err}).ServeHTTP(recorder,
				transitionRequest(invoiceRoute+"/invoice-1/void", "", `"v2"`))
			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, test.status, recorder.Body.String())
			}
			if got := problemCode(t, recorder); got != test.code {
				t.Fatalf("code = %q, want %q", got, test.code)
			}
		})
	}
}

// TestTransitionStoresNoResponseBody proves a money-class lifecycle POST stores
// status and entity tag only, never a body or content type.
func TestTransitionStoresNoResponseBody(t *testing.T) {
	store := &recordingStore{stubStore: stubStore{claimed: true}}
	shell, _ := testShellWithStore(t, store)
	recorder := httptest.NewRecorder()
	invoiceMuxWithShell(t, &fakeInvoiceAPI{}, shell).ServeHTTP(recorder,
		transitionRequest(invoiceRoute+"/invoice-1/issue", "", `"v2"`))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if len(store.completed) != 1 {
		t.Fatalf("completed records = %d, want 1", len(store.completed))
	}
	stored := store.completed[0]
	if stored.Body != nil || stored.ContentType != "" {
		t.Fatalf("money-class transition stored a body: %+v", stored)
	}
	if stored.Status != http.StatusOK || stored.ETag != `"v3"` || stored.Location != "" {
		t.Fatalf("stored response = %+v", stored)
	}
}

func TestCreateInvoiceReplayReturnsStoredResponse(t *testing.T) {
	store := &stubStore{}
	shell, keys := testShellWithStore(t, store)
	fingerprint := keys.Fingerprint(idempotency.Scope{
		Company:  "company-1",
		Facility: "facility-1",
		Issuer:   "urn:test",
		Subject:  "tester",
		Method:   http.MethodPost,
		Path:     invoiceRoute,
	}, []byte(invoiceRequestBody))
	store.found = &idempotency.Found{
		Fingerprint: fingerprint,
		KeyID:       keys.KeyID(),
		Replayable:  true,
		Response: idempotency.StoredResponse{
			Status:   http.StatusCreated,
			Location: invoiceRoute + "/invoice-1",
			ETag:     `"v1"`,
		},
	}
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMuxWithShell(t, api, shell).ServeHTTP(recorder,
		idempotentInvoiceRequest(http.MethodPost, invoiceRoute, invoiceRequestBody))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Location"); got != invoiceRoute+"/invoice-1" {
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

func TestIssueInvoiceReplayReturnsStoredResponse(t *testing.T) {
	store := &stubStore{}
	shell, keys := testShellWithStore(t, store)
	path := invoiceRoute + "/invoice-1/issue"
	fingerprint := keys.Fingerprint(idempotency.Scope{
		Company:  "company-1",
		Facility: "facility-1",
		Issuer:   "urn:test",
		Subject:  "tester",
		Method:   http.MethodPost,
		Path:     path,
	}, []byte(""))
	store.found = &idempotency.Found{
		Fingerprint: fingerprint,
		KeyID:       keys.KeyID(),
		Replayable:  true,
		Response:    idempotency.StoredResponse{Status: http.StatusOK, ETag: `"v3"`},
	}
	api := &fakeInvoiceAPI{}
	recorder := httptest.NewRecorder()
	invoiceMuxWithShell(t, api, shell).ServeHTTP(recorder, transitionRequest(path, "", `"v2"`))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v3"` {
		t.Fatalf("etag = %q, want \"v3\"", got)
	}
	if got := recorder.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("Idempotency-Replayed = %q, want true", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("replay body = %q, want empty", recorder.Body.String())
	}
	if api.issueCalls != 0 {
		t.Fatalf("issue calls = %d, want 0 on a replay", api.issueCalls)
	}
}

func TestHandlersRequireTenantScope(t *testing.T) {
	tests := []struct {
		name   string
		method string
		target string
		body   string
	}{
		{name: "create", method: http.MethodPost, target: invoiceRoute, body: invoiceRequestBody},
		{name: "list", method: http.MethodGet, target: invoiceRoute},
		{name: "get", method: http.MethodGet, target: invoiceRoute + "/invoice-1"},
		{name: "update", method: http.MethodPut, target: invoiceRoute + "/invoice-1", body: invoiceRequestBody},
		{name: "issue", method: http.MethodPost, target: invoiceRoute + "/invoice-1/issue"},
		{name: "void", method: http.MethodPost, target: invoiceRoute + "/invoice-1/void"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.target, strings.NewReader(test.body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Idempotency-Key", "test-key-1234")
			request.Header.Set("If-Match", `"v1"`)
			recorder := httptest.NewRecorder()
			invoiceMux(t, &fakeInvoiceAPI{}).ServeHTTP(recorder, request)
			if recorder.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", recorder.Code, recorder.Body.String())
			}
			if got := problemCode(t, recorder); got != "tenant.scope_missing" {
				t.Fatalf("code = %q", got)
			}
		})
	}
}
