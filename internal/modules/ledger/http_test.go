package ledger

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

const accountRequestBody = `{"code":"1000","name":"Cash","kind":"asset"}`

const periodRequestBody = `{"period":"2026-11"}`

const journalRequestBody = `{"period":"2026-11","source":"manual","source_id":"manual-1","lines":[{"account_id":"account-1","debit_minor":1000,"credit_minor":0,"currency":"IDR"},{"account_id":"account-2","debit_minor":0,"credit_minor":1000,"currency":"IDR"}]}`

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
// a money-class route stores no body and no content type.
type recordingStore struct {
	stubStore
	completed []idempotency.StoredResponse
}

func (s *recordingStore) Complete(_ context.Context, _ postgres.Querier, _ string, response idempotency.StoredResponse, _ int) error {
	s.completed = append(s.completed, response)
	return nil
}

// testShellWithStore returns a stub shell and the fingerprinter it uses.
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

// ledgerRequest builds a request with a tenant scope but no identity.
func ledgerRequest(method, target, body string) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	ctx := tenancy.With(request.Context(), testScope())
	return request.WithContext(ctx)
}

// idempotentRequest adds the verified principal and the money class the route
// middleware would supply.
func idempotentRequest(method, target, body string) *http.Request {
	request := ledgerRequest(method, target, body)
	request.Header.Set("Idempotency-Key", "test-key-1234")
	ctx := auth.With(request.Context(), auth.Principal{Issuer: "urn:test", Subject: "tester"})
	ctx = httpapi.WithIdempotencyClass(ctx, contracts.IdempotencyMoney)
	return request.WithContext(ctx)
}

type fakeLedgerAPI struct {
	failure error

	account      *Account
	accounts     []Account
	createCalls  int
	createInput  AccountInput
	listAccounts int
	listLimit    int
	afterCode    string
	afterID      string

	period        *FiscalPeriod
	periods       []FiscalPeriod
	openCalls     int
	openPeriod    string
	listPeriods   int
	afterPeriod   string
	getPeriod     string
	closeCalls    int
	closePeriod   string
	closeVersion  int64
	journal       *Journal
	journals      []Journal
	postCalls     int
	postInput     JournalInput
	listJournals  int
	afterPostedAt string
	afterJournal  string
	getJournalID  string
}

func (f *fakeLedgerAPI) CreateAccount(_ context.Context, _ postgres.Querier, scope contracts.TenantScope, input AccountInput) (*Account, error) {
	f.createCalls++
	f.createInput = input
	if f.failure != nil {
		return nil, f.failure
	}
	return &Account{
		ID:        "account-1",
		Version:   1,
		CompanyID: scope.CompanyID,
		Code:      input.Code,
		Name:      input.Name,
		Kind:      input.Kind,
		CreatedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
	}, nil
}

func (f *fakeLedgerAPI) GetAccount(_ context.Context, _ contracts.TenantScope, id string) (*Account, error) {
	if f.failure != nil {
		return nil, f.failure
	}
	if f.account != nil {
		return f.account, nil
	}
	return &Account{
		ID:        id,
		Version:   3,
		CompanyID: "company-1",
		Code:      "1000",
		Name:      "Cash",
		Kind:      AccountAsset,
		CreatedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
	}, nil
}

func (f *fakeLedgerAPI) ListAccounts(_ context.Context, _ contracts.TenantScope, limit int, afterCode, afterID string) ([]Account, error) {
	f.listAccounts++
	f.listLimit = limit
	f.afterCode = afterCode
	f.afterID = afterID
	if f.failure != nil {
		return nil, f.failure
	}
	return f.accounts, nil
}

func (f *fakeLedgerAPI) OpenFiscalPeriod(_ context.Context, _ postgres.Querier, scope contracts.TenantScope, period string) (*FiscalPeriod, error) {
	f.openCalls++
	f.openPeriod = period
	if f.failure != nil {
		return nil, f.failure
	}
	return &FiscalPeriod{CompanyID: scope.CompanyID, Period: period, Status: PeriodOpen, Version: 1}, nil
}

func (f *fakeLedgerAPI) GetFiscalPeriod(_ context.Context, _ contracts.TenantScope, period string) (*FiscalPeriod, error) {
	f.getPeriod = period
	if f.failure != nil {
		return nil, f.failure
	}
	if f.period != nil {
		return f.period, nil
	}
	return &FiscalPeriod{CompanyID: "company-1", Period: period, Status: PeriodOpen, Version: 2}, nil
}

func (f *fakeLedgerAPI) ListFiscalPeriods(_ context.Context, _ contracts.TenantScope, limit int, afterPeriod string) ([]FiscalPeriod, error) {
	f.listPeriods++
	f.listLimit = limit
	f.afterPeriod = afterPeriod
	if f.failure != nil {
		return nil, f.failure
	}
	return f.periods, nil
}

func (f *fakeLedgerAPI) CloseFiscalPeriod(_ context.Context, _ postgres.Querier, _ contracts.TenantScope, period string, version int64) (int64, error) {
	f.closeCalls++
	f.closePeriod = period
	f.closeVersion = version
	if f.failure != nil {
		return 0, f.failure
	}
	return version + 1, nil
}

func (f *fakeLedgerAPI) PostJournal(_ context.Context, _ postgres.Querier, scope contracts.TenantScope, input JournalInput) (*Journal, error) {
	f.postCalls++
	f.postInput = input
	if f.failure != nil {
		return nil, f.failure
	}
	journal := &Journal{
		ID:         "journal-1",
		CompanyID:  scope.CompanyID,
		FacilityID: scope.FacilityID,
		Period:     input.Period,
		Source:     input.Source,
		SourceID:   input.SourceID,
		PostedAt:   time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
	}
	for _, line := range input.Lines {
		journal.Lines = append(journal.Lines, JournalLine{
			ID:          "line-" + line.AccountID,
			AccountID:   line.AccountID,
			DebitMinor:  line.DebitMinor,
			CreditMinor: line.CreditMinor,
			Currency:    line.Currency,
			JournalID:   journal.ID,
		})
	}
	return journal, nil
}

func (f *fakeLedgerAPI) GetJournal(_ context.Context, _ contracts.TenantScope, id string) (*Journal, error) {
	f.getJournalID = id
	if f.failure != nil {
		return nil, f.failure
	}
	if f.journal != nil {
		return f.journal, nil
	}
	return &Journal{
		ID:         id,
		CompanyID:  "company-1",
		FacilityID: "facility-1",
		Period:     "2026-11",
		Source:     "manual",
		SourceID:   "manual-1",
		PostedAt:   time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
		Lines: []JournalLine{
			{ID: "line-1", JournalID: id, AccountID: "account-1", DebitMinor: 1000, Currency: "IDR"},
			{ID: "line-2", JournalID: id, AccountID: "account-2", CreditMinor: 1000, Currency: "IDR"},
		},
	}, nil
}

func (f *fakeLedgerAPI) ListJournals(_ context.Context, _ contracts.TenantScope, limit int, afterPostedAt, afterID string) ([]Journal, error) {
	f.listJournals++
	f.listLimit = limit
	f.afterPostedAt = afterPostedAt
	f.afterJournal = afterID
	if f.failure != nil {
		return nil, f.failure
	}
	return f.journals, nil
}

func ledgerMuxWithShell(t *testing.T, api ledgerAPI, shell *httpapi.Shell) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	for _, route := range ledgerRoutes(api, shell) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

func ledgerMux(t *testing.T, api ledgerAPI) http.Handler {
	t.Helper()
	return ledgerMuxWithShell(t, api, testShell(t))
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

// TestLedgerRouteContract pins every ledger route's permission and idempotency
// metadata, so a permission or class typo cannot pass verification.
func TestLedgerRouteContract(t *testing.T) {
	type contract struct {
		permission  string
		idempotency contracts.IdempotencyClass
	}
	want := map[string]contract{
		http.MethodPost + " " + accountRoute:                    {permission: "ledger.account.write", idempotency: contracts.IdempotencyMoney},
		http.MethodGet + " " + accountRoute:                     {permission: "ledger.account.read", idempotency: contracts.IdempotencyNone},
		http.MethodGet + " " + accountRoute + "/{id}":           {permission: "ledger.account.read", idempotency: contracts.IdempotencyNone},
		http.MethodPost + " " + periodRoute:                     {permission: "ledger.period.close", idempotency: contracts.IdempotencyMoney},
		http.MethodGet + " " + periodRoute:                      {permission: "ledger.period.read", idempotency: contracts.IdempotencyNone},
		http.MethodGet + " " + periodRoute + "/{period}":        {permission: "ledger.period.read", idempotency: contracts.IdempotencyNone},
		http.MethodPost + " " + periodRoute + "/{period}/close": {permission: "ledger.period.close", idempotency: contracts.IdempotencyMoney},
		http.MethodPost + " " + journalRoute:                    {permission: "ledger.journal.post", idempotency: contracts.IdempotencyMoney},
		http.MethodGet + " " + journalRoute:                     {permission: "ledger.journal.read", idempotency: contracts.IdempotencyNone},
		http.MethodGet + " " + journalRoute + "/{id}":           {permission: "ledger.journal.read", idempotency: contracts.IdempotencyNone},
	}
	routes := ledgerRoutes(&fakeLedgerAPI{}, testShell(t))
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

func TestCreateAccount(t *testing.T) {
	api := &fakeLedgerAPI{}
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, idempotentRequest(http.MethodPost, accountRoute, accountRequestBody))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if got := recorder.Header().Get("Location"); got != accountRoute+"/account-1" {
		t.Fatalf("location = %q", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("create body = %q, want empty", recorder.Body.String())
	}
	if api.createCalls != 1 {
		t.Fatalf("create calls = %d, want 1", api.createCalls)
	}
	if api.createInput.Code != "1000" || api.createInput.Name != "Cash" || api.createInput.Kind != AccountAsset {
		t.Fatalf("create input = %+v", api.createInput)
	}
}

func TestCreateAccountRequiresIdempotencyKey(t *testing.T) {
	api := &fakeLedgerAPI{}
	request := idempotentRequest(http.MethodPost, accountRoute, accountRequestBody)
	request.Header.Del("Idempotency-Key")
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, request)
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

func TestCreateAccountRejectsServerOwnedField(t *testing.T) {
	api := &fakeLedgerAPI{}
	body := `{"code":"1000","name":"Cash","kind":"asset","company_id":"other"}`
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, idempotentRequest(http.MethodPost, accountRoute, body))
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

func TestGetAccount(t *testing.T) {
	recorder := httptest.NewRecorder()
	ledgerMux(t, &fakeLedgerAPI{}).ServeHTTP(recorder, ledgerRequest(http.MethodGet, accountRoute+"/account-1", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v3"` {
		t.Fatalf("etag = %q, want \"v3\"", got)
	}
	var body accountBody
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.ID != "account-1" || body.Version != 3 || body.CompanyID != "company-1" {
		t.Fatalf("body = %+v", body)
	}
	if body.Code != "1000" || body.Name != "Cash" || body.Kind != AccountAsset {
		t.Fatalf("body = %+v", body)
	}
}

func TestGetAccountNotFound(t *testing.T) {
	recorder := httptest.NewRecorder()
	ledgerMux(t, &fakeLedgerAPI{failure: ErrAccountNotFound}).ServeHTTP(recorder, ledgerRequest(http.MethodGet, accountRoute+"/missing", ""))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "ledger.account.not_found" {
		t.Fatalf("code = %q", got)
	}
}

func TestListAccounts(t *testing.T) {
	api := &fakeLedgerAPI{accounts: []Account{
		{ID: "account-1", Version: 1, Code: "1000", Name: "Cash", Kind: AccountAsset},
		{ID: "account-2", Version: 1, Code: "2000", Name: "Payable", Kind: AccountLiability},
		{ID: "account-3", Version: 1, Code: "3000", Name: "Revenue", Kind: AccountRevenue},
	}}
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, ledgerRequest(http.MethodGet, accountRoute+"?limit=2", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != "" {
		t.Fatalf("list etag = %q, want none", got)
	}
	if api.listLimit != 3 {
		t.Fatalf("list limit = %d, want 3", api.listLimit)
	}
	var collection struct {
		Items      []accountBody `json:"items"`
		NextCursor *string       `json:"next_cursor"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &collection); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if len(collection.Items) != 2 || collection.NextCursor == nil {
		t.Fatalf("collection = %+v", collection)
	}
	afterCode, afterID, err := httpapi.DecodeCursor(accountRoute, *collection.NextCursor)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	if afterCode != "2000" || afterID != "account-2" {
		t.Fatalf("cursor = %q/%q, want 2000/account-2", afterCode, afterID)
	}

	next := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(next, ledgerRequest(http.MethodGet, accountRoute+"?limit=2&cursor="+*collection.NextCursor, ""))
	if next.Code != http.StatusOK {
		t.Fatalf("next status = %d, want 200: %s", next.Code, next.Body.String())
	}
	if api.afterCode != "2000" || api.afterID != "account-2" {
		t.Fatalf("list after = %q/%q", api.afterCode, api.afterID)
	}
}

func TestOpenPeriod(t *testing.T) {
	api := &fakeLedgerAPI{}
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, idempotentRequest(http.MethodPost, periodRoute, periodRequestBody))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if got := recorder.Header().Get("Location"); got != periodRoute+"/2026-11" {
		t.Fatalf("location = %q", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("open body = %q, want empty", recorder.Body.String())
	}
	if api.openCalls != 1 || api.openPeriod != "2026-11" {
		t.Fatalf("open call = %d period %q", api.openCalls, api.openPeriod)
	}
}

func TestGetPeriod(t *testing.T) {
	closedAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	api := &fakeLedgerAPI{period: &FiscalPeriod{
		CompanyID: "company-1",
		Period:    "2026-11",
		Status:    PeriodClosed,
		Version:   2,
		ClosedAt:  &closedAt,
	}}
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, ledgerRequest(http.MethodGet, periodRoute+"/2026-11", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("etag = %q, want \"v2\"", got)
	}
	var body periodBody
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.Period != "2026-11" || body.Status != PeriodClosed || body.Version != 2 {
		t.Fatalf("body = %+v", body)
	}
	if body.ClosedAt == nil || !body.ClosedAt.Equal(closedAt) {
		t.Fatalf("closed_at = %v, want %v", body.ClosedAt, closedAt)
	}
}

func TestGetPeriodNotFound(t *testing.T) {
	recorder := httptest.NewRecorder()
	ledgerMux(t, &fakeLedgerAPI{failure: ErrPeriodNotFound}).ServeHTTP(recorder, ledgerRequest(http.MethodGet, periodRoute+"/2026-11", ""))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "ledger.period.not_found" {
		t.Fatalf("code = %q", got)
	}
}

func TestListPeriods(t *testing.T) {
	api := &fakeLedgerAPI{periods: []FiscalPeriod{
		{CompanyID: "company-1", Period: "2026-10", Status: PeriodClosed, Version: 2},
		{CompanyID: "company-1", Period: "2026-11", Status: PeriodOpen, Version: 1},
		{CompanyID: "company-1", Period: "2026-12", Status: PeriodOpen, Version: 1},
	}}
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, ledgerRequest(http.MethodGet, periodRoute+"?limit=2", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != "" {
		t.Fatalf("list etag = %q, want none", got)
	}
	if api.listLimit != 3 {
		t.Fatalf("list limit = %d, want 3", api.listLimit)
	}
	var collection struct {
		Items      []periodBody `json:"items"`
		NextCursor *string      `json:"next_cursor"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &collection); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if len(collection.Items) != 2 || collection.NextCursor == nil {
		t.Fatalf("collection = %+v", collection)
	}
	afterPeriod, _, err := httpapi.DecodeCursor(periodRoute, *collection.NextCursor)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	if afterPeriod != "2026-11" {
		t.Fatalf("cursor period = %q, want 2026-11", afterPeriod)
	}
}

func TestClosePeriod(t *testing.T) {
	api := &fakeLedgerAPI{}
	request := idempotentRequest(http.MethodPost, periodRoute+"/2026-11/close", "")
	request.Header.Set("If-Match", `"v1"`)
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("etag = %q, want \"v2\"", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("close body = %q, want empty", recorder.Body.String())
	}
	if api.closeCalls != 1 || api.closePeriod != "2026-11" || api.closeVersion != 1 {
		t.Fatalf("close call = %d period %q version %d", api.closeCalls, api.closePeriod, api.closeVersion)
	}
}

func TestClosePeriodRequiresIfMatch(t *testing.T) {
	for _, ifMatch := range []string{"", `"v0"`, `W/"v1"`, `"v1", "v2"`, `*`} {
		api := &fakeLedgerAPI{}
		request := idempotentRequest(http.MethodPost, periodRoute+"/2026-11/close", "")
		if ifMatch != "" {
			request.Header.Set("If-Match", ifMatch)
		}
		recorder := httptest.NewRecorder()
		ledgerMux(t, api).ServeHTTP(recorder, request)
		wantStatus := http.StatusPreconditionRequired
		wantCode := "http.precondition_required"
		if ifMatch != "" {
			wantStatus = http.StatusBadRequest
			wantCode = "http.precondition_invalid"
		}
		if recorder.Code != wantStatus {
			t.Fatalf("If-Match %q status = %d, want %d: %s", ifMatch, recorder.Code, wantStatus, recorder.Body.String())
		}
		if got := problemCode(t, recorder); got != wantCode {
			t.Fatalf("If-Match %q code = %q, want %q", ifMatch, got, wantCode)
		}
		if api.closeCalls != 0 {
			t.Fatalf("If-Match %q close calls = %d, want 0", ifMatch, api.closeCalls)
		}
	}
}

func TestClosePeriodConflicts(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "stale version", err: ErrPeriodVersionConflict, status: http.StatusPreconditionFailed, code: "ledger.period.version_conflict"},
		{name: "already closed", err: ErrPeriodClosed, status: http.StatusConflict, code: "ledger.period.closed"},
		{name: "absent", err: ErrPeriodNotFound, status: http.StatusNotFound, code: "ledger.period.not_found"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := idempotentRequest(http.MethodPost, periodRoute+"/2026-11/close", "")
			request.Header.Set("If-Match", `"v3"`)
			recorder := httptest.NewRecorder()
			ledgerMux(t, &fakeLedgerAPI{failure: test.err}).ServeHTTP(recorder, request)
			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, test.status, recorder.Body.String())
			}
			if got := problemCode(t, recorder); got != test.code {
				t.Fatalf("code = %q, want %q", got, test.code)
			}
		})
	}
}

func TestPostJournal(t *testing.T) {
	api := &fakeLedgerAPI{}
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, idempotentRequest(http.MethodPost, journalRoute, journalRequestBody))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if got := recorder.Header().Get("Location"); got != journalRoute+"/journal-1" {
		t.Fatalf("location = %q", got)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("post body = %q, want empty", recorder.Body.String())
	}
	if api.postCalls != 1 {
		t.Fatalf("post calls = %d, want 1", api.postCalls)
	}
	if api.postInput.Period != "2026-11" || api.postInput.Source != "manual" || api.postInput.SourceID != "manual-1" {
		t.Fatalf("post input = %+v", api.postInput)
	}
	if len(api.postInput.Lines) != 2 || api.postInput.Lines[0].DebitMinor != 1000 || api.postInput.Lines[1].CreditMinor != 1000 {
		t.Fatalf("post lines = %+v", api.postInput.Lines)
	}
}

func TestPostJournalReportsValidation(t *testing.T) {
	invalid := journalFixture()
	invalid.Lines[1].CreditMinor = 900
	failure := ValidateJournal(invalid)
	if failure == nil {
		t.Fatal("the fixture must be invalid")
	}
	recorder := httptest.NewRecorder()
	ledgerMux(t, &fakeLedgerAPI{failure: failure}).ServeHTTP(recorder, idempotentRequest(http.MethodPost, journalRoute, journalRequestBody))
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "ledger.validation_failed" {
		t.Fatalf("code = %q", got)
	}
	gotFields := problemFields(t, recorder)
	wantFields := fieldFailures(failure)
	if len(gotFields) != len(wantFields) {
		t.Fatalf("fields = %+v, want %+v", gotFields, wantFields)
	}
	for index := range wantFields {
		if gotFields[index] != wantFields[index] {
			t.Fatalf("field %d = %+v, want %+v", index, gotFields[index], wantFields[index])
		}
	}
}

func TestPostJournalConflicts(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "duplicate source", err: ErrJournalSourceConflict, status: http.StatusConflict, code: "ledger.journal.source_conflict"},
		{name: "closed period", err: ErrPeriodClosed, status: http.StatusConflict, code: "ledger.period.closed"},
		{name: "absent period", err: ErrPeriodNotFound, status: http.StatusNotFound, code: "ledger.period.not_found"},
		{name: "foreign account", err: ErrJournalAccountNotFound, status: http.StatusUnprocessableEntity, code: "ledger.journal.account_not_found"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ledgerMux(t, &fakeLedgerAPI{failure: test.err}).ServeHTTP(recorder, idempotentRequest(http.MethodPost, journalRoute, journalRequestBody))
			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, test.status, recorder.Body.String())
			}
			if got := problemCode(t, recorder); got != test.code {
				t.Fatalf("code = %q, want %q", got, test.code)
			}
		})
	}
}

func TestGetJournal(t *testing.T) {
	recorder := httptest.NewRecorder()
	ledgerMux(t, &fakeLedgerAPI{}).ServeHTTP(recorder, ledgerRequest(http.MethodGet, journalRoute+"/journal-1", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	var body journalBody
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.ID != "journal-1" || body.Period != "2026-11" || body.Source != "manual" || body.SourceID != "manual-1" {
		t.Fatalf("body = %+v", body)
	}
	if len(body.Lines) != 2 {
		t.Fatalf("lines = %+v", body.Lines)
	}
	if body.Lines[0].DebitMinor != 1000 || body.Lines[1].CreditMinor != 1000 {
		t.Fatalf("lines = %+v", body.Lines)
	}
	if body.Lines[0].Currency != "IDR" {
		t.Fatalf("line currency = %q", body.Lines[0].Currency)
	}
}

func TestGetJournalNotFound(t *testing.T) {
	recorder := httptest.NewRecorder()
	ledgerMux(t, &fakeLedgerAPI{failure: ErrJournalNotFound}).ServeHTTP(recorder, ledgerRequest(http.MethodGet, journalRoute+"/missing", ""))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", recorder.Code, recorder.Body.String())
	}
	if got := problemCode(t, recorder); got != "ledger.journal.not_found" {
		t.Fatalf("code = %q", got)
	}
}

func TestListJournals(t *testing.T) {
	posted := time.Date(2026, 11, 29, 10, 0, 0, 123456789, time.UTC)
	api := &fakeLedgerAPI{journals: []Journal{
		{ID: "journal-3", Period: "2026-11", PostedAt: posted.Add(2 * time.Minute)},
		{ID: "journal-2", Period: "2026-11", PostedAt: posted.Add(time.Minute)},
		{ID: "journal-1", Period: "2026-11", PostedAt: posted},
	}}
	recorder := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(recorder, ledgerRequest(http.MethodGet, journalRoute+"?limit=2", ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("ETag"); got != "" {
		t.Fatalf("list etag = %q, want none", got)
	}
	if api.listLimit != 3 {
		t.Fatalf("list limit = %d, want 3", api.listLimit)
	}
	var collection struct {
		Items      []journalSummaryBody `json:"items"`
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
	for _, item := range raw.Items {
		if _, exists := item["lines"]; exists {
			t.Fatalf("list item carries a lines member: %v", item)
		}
	}
	afterPostedAt, afterID, err := httpapi.DecodeCursor(journalRoute, *collection.NextCursor)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	if afterID != "journal-2" {
		t.Fatalf("cursor id = %q, want journal-2", afterID)
	}
	if afterPostedAt != posted.Add(time.Minute).Format(time.RFC3339Nano) {
		t.Fatalf("cursor key = %q", afterPostedAt)
	}

	next := httptest.NewRecorder()
	ledgerMux(t, api).ServeHTTP(next, ledgerRequest(http.MethodGet, journalRoute+"?limit=2&cursor="+*collection.NextCursor, ""))
	if next.Code != http.StatusOK {
		t.Fatalf("next status = %d, want 200: %s", next.Code, next.Body.String())
	}
	if api.afterPostedAt != afterPostedAt || api.afterJournal != "journal-2" {
		t.Fatalf("list after = %q/%q", api.afterPostedAt, api.afterJournal)
	}
}

func TestMoneyClassRoutesStoreNoResponseBody(t *testing.T) {
	tests := []struct {
		name     string
		target   string
		body     string
		ifMatch  string
		wantETag string
	}{
		{name: "create account", target: accountRoute, body: accountRequestBody, wantETag: `"v1"`},
		{name: "open period", target: periodRoute, body: periodRequestBody, wantETag: `"v1"`},
		{name: "post journal", target: journalRoute, body: journalRequestBody, wantETag: `"v1"`},
		{name: "close period", target: periodRoute + "/2026-11/close", ifMatch: `"v1"`, wantETag: `"v2"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &recordingStore{stubStore: stubStore{claimed: true}}
			shell, _ := testShellWithStore(t, store)
			request := idempotentRequest(http.MethodPost, test.target, test.body)
			if test.ifMatch != "" {
				request.Header.Set("If-Match", test.ifMatch)
			}
			recorder := httptest.NewRecorder()
			ledgerMuxWithShell(t, &fakeLedgerAPI{}, shell).ServeHTTP(recorder, request)
			if recorder.Code != http.StatusCreated && recorder.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
			}
			if len(store.completed) != 1 {
				t.Fatalf("completed records = %d, want 1", len(store.completed))
			}
			stored := store.completed[0]
			if stored.Body != nil || stored.ContentType != "" {
				t.Fatalf("money-class route stored a body: %+v", stored)
			}
			if stored.ETag != test.wantETag {
				t.Fatalf("stored etag = %q, want %q", stored.ETag, test.wantETag)
			}
		})
	}
}

func TestHandlersRequireTenantScope(t *testing.T) {
	tests := []struct {
		name   string
		method string
		target string
		body   string
	}{
		{name: "create account", method: http.MethodPost, target: accountRoute, body: accountRequestBody},
		{name: "list accounts", method: http.MethodGet, target: accountRoute},
		{name: "get account", method: http.MethodGet, target: accountRoute + "/account-1"},
		{name: "open period", method: http.MethodPost, target: periodRoute, body: periodRequestBody},
		{name: "list periods", method: http.MethodGet, target: periodRoute},
		{name: "get period", method: http.MethodGet, target: periodRoute + "/2026-11"},
		{name: "close period", method: http.MethodPost, target: periodRoute + "/2026-11/close"},
		{name: "post journal", method: http.MethodPost, target: journalRoute, body: journalRequestBody},
		{name: "list journals", method: http.MethodGet, target: journalRoute},
		{name: "get journal", method: http.MethodGet, target: journalRoute + "/journal-1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.target, strings.NewReader(test.body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Idempotency-Key", "test-key-1234")
			request.Header.Set("If-Match", `"v1"`)
			recorder := httptest.NewRecorder()
			ledgerMux(t, &fakeLedgerAPI{}).ServeHTTP(recorder, request)
			if recorder.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", recorder.Code, recorder.Body.String())
			}
			if got := problemCode(t, recorder); got != "tenant.scope_missing" {
				t.Fatalf("code = %q", got)
			}
		})
	}
}
