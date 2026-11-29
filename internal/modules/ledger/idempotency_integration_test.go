//go:build integration

package ledger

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

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/audit"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
	"github.com/ivannau/hygieia-erp/internal/platform/httpapi"
	"github.com/ivannau/hygieia-erp/internal/platform/idempotency"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

// ledgerIntegrationMux wires the real shell, service, repository, and database
// behind the ledger routes.
func ledgerIntegrationMux(t *testing.T, pool *postgres.Pool) http.Handler {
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
	for _, route := range ledgerRoutes(service, shell) {
		mux.Handle(route.Method+" "+route.Pattern, route.Handler)
	}
	return mux
}

// ledgerIntegrationRequest builds a request with the tenant scope, verified
// principal, and request identifier the platform would establish.
func ledgerIntegrationRequest(scope contracts.TenantScope, method, target, body, ifMatch, requestID string) *http.Request {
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

// ledgerPostRequest builds a money-class POST with an idempotency key.
func ledgerPostRequest(scope contracts.TenantScope, target, body, ifMatch, key, requestID string) *http.Request {
	request := ledgerIntegrationRequest(scope, http.MethodPost, target, body, ifMatch, requestID)
	request.Header.Set("Idempotency-Key", key)
	ctx := httpapi.WithIdempotencyClass(request.Context(), contracts.IdempotencyMoney)
	return request.WithContext(ctx)
}

func accountJSON(code, name, kind string) string {
	return fmt.Sprintf(`{"code":%q,"name":%q,"kind":%q}`, code, name, kind)
}

func journalJSON(period, source, sourceID, debitAccountID, creditAccountID string) string {
	return fmt.Sprintf(`{"period":%q,"source":%q,"source_id":%q,"lines":[`+
		`{"account_id":%q,"debit_minor":1000,"credit_minor":0,"currency":"IDR"},`+
		`{"account_id":%q,"debit_minor":0,"credit_minor":1000,"currency":"IDR"}]}`,
		period, source, sourceID, debitAccountID, creditAccountID)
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

// locationID returns the last path segment of a Location header.
func locationID(t *testing.T, prefix, location string) string {
	t.Helper()
	if !strings.HasPrefix(location, prefix+"/") {
		t.Fatalf("location = %q, want the %s/ prefix", location, prefix)
	}
	id := strings.TrimPrefix(location, prefix+"/")
	if id == "" || strings.Contains(id, "/") {
		t.Fatalf("location = %q, want one identifier", location)
	}
	return id
}

// createIntegrationAccount creates one account through the HTTP route and
// returns its identifier.
func createIntegrationAccount(t *testing.T, mux http.Handler, scope contracts.TenantScope, code, kind string) string {
	t.Helper()
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, ledgerPostRequest(scope, accountRoute, accountJSON(code, "Account "+code, kind),
		"", "it-"+ids.New().New(), "req-account-"+code))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("create account %s status = %d: %s", code, recorder.Code, recorder.Body.String())
	}
	return locationID(t, accountRoute, recorder.Header().Get("Location"))
}

// openIntegrationPeriod opens one fiscal period through the HTTP route.
func openIntegrationPeriod(t *testing.T, mux http.Handler, scope contracts.TenantScope, period string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, ledgerPostRequest(scope, periodRoute, fmt.Sprintf(`{"period":%q}`, period),
		"", "it-"+ids.New().New(), "req-period-"+period))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("open period status = %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestCreateAccountIdempotencyLifecycle(t *testing.T) {
	pool := testPool(t)
	mux := ledgerIntegrationMux(t, pool)
	companyID, facilityID := uniqueScope("account-idempotency")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	key := "it-" + ids.New().New()
	body := accountJSON("1000", "Cash", "asset")

	first := httptest.NewRecorder()
	mux.ServeHTTP(first, ledgerPostRequest(scope, accountRoute, body, "", key, "req-first"))
	if first.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201: %s", first.Code, first.Body.String())
	}
	location := first.Header().Get("Location")
	accountID := locationID(t, accountRoute, location)
	if got := first.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if first.Body.Len() != 0 {
		t.Fatalf("create body = %q, want empty", first.Body.String())
	}
	if got := first.Header().Get("Idempotency-Replayed"); got != "" {
		t.Fatalf("first response is marked replayed: %q", got)
	}
	if got := accountIDsForCode(t, pool, companyID, "1000"); len(got) != 1 || got[0] != accountID {
		t.Fatalf("account ids = %v, want [%s]", got, accountID)
	}

	stored, err := idempotency.NewRepository().Find(context.Background(), pool.Querier(),
		integrationScope(scope, accountRoute), key)
	if err != nil {
		t.Fatalf("find idempotency record: %v", err)
	}
	if stored == nil {
		t.Fatal("idempotency record not found")
	}
	if len(stored.Response.Body) != 0 || stored.Response.ContentType != "" {
		t.Fatalf("money-class row stored a body: %+v", stored.Response)
	}
	if stored.Response.Status != http.StatusCreated || stored.Response.Location != location || stored.Response.ETag != `"v1"` {
		t.Fatalf("stored response = %+v", stored.Response)
	}

	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, ledgerPostRequest(scope, accountRoute, body, "", key, "req-replay"))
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
	if got := accountIDsForCode(t, pool, companyID, "1000"); len(got) != 1 {
		t.Fatalf("accounts after replay = %v, want 1", got)
	}

	reused := httptest.NewRecorder()
	mux.ServeHTTP(reused, ledgerPostRequest(scope, accountRoute, accountJSON("2000", "Payable", "liability"), "", key, "req-reused"))
	if reused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reused key status = %d, want 422: %s", reused.Code, reused.Body.String())
	}
	if got := problemCode(t, reused); got != "http.idempotency_key_reused" {
		t.Fatalf("reused key code = %q", got)
	}
	if got := accountIDsForCode(t, pool, companyID, "1000"); len(got) != 1 {
		t.Fatalf("accounts after reuse = %v, want 1", got)
	}
	if got := accountIDsForCode(t, pool, companyID, "2000"); len(got) != 0 {
		t.Fatalf("reused key created an account: %v", got)
	}
}

func TestJournalIdempotencyAndReplay(t *testing.T) {
	pool := testPool(t)
	mux := ledgerIntegrationMux(t, pool)
	companyID, facilityID := uniqueScope("journal-idempotency")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cashID := createIntegrationAccount(t, mux, scope, "1000", "asset")
	revenueID := createIntegrationAccount(t, mux, scope, "4000", "revenue")
	openIntegrationPeriod(t, mux, scope, "2026-11")

	sourceID := "manual-" + ids.New().New()
	body := journalJSON("2026-11", "manual", sourceID, cashID, revenueID)
	key := "it-" + ids.New().New()

	first := httptest.NewRecorder()
	mux.ServeHTTP(first, ledgerPostRequest(scope, journalRoute, body, "", key, "req-post"))
	if first.Code != http.StatusCreated {
		t.Fatalf("post status = %d, want 201: %s", first.Code, first.Body.String())
	}
	location := first.Header().Get("Location")
	journalID := locationID(t, journalRoute, location)
	if got := first.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("etag = %q, want \"v1\"", got)
	}
	if first.Body.Len() != 0 {
		t.Fatalf("post body = %q, want empty", first.Body.String())
	}
	if got := journalIDsForSource(t, pool, companyID, "manual", sourceID); len(got) != 1 || got[0] != journalID {
		t.Fatalf("journals = %v, want [%s]", got, journalID)
	}

	stored, err := idempotency.NewRepository().Find(context.Background(), pool.Querier(),
		integrationScope(scope, journalRoute), key)
	if err != nil {
		t.Fatalf("find idempotency record: %v", err)
	}
	if stored == nil {
		t.Fatal("idempotency record not found")
	}
	if len(stored.Response.Body) != 0 || stored.Response.ContentType != "" {
		t.Fatalf("money-class row stored a ledger body: %+v", stored.Response)
	}
	if stored.Response.Status != http.StatusCreated || stored.Response.Location != location || stored.Response.ETag != `"v1"` {
		t.Fatalf("stored response = %+v", stored.Response)
	}

	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, ledgerPostRequest(scope, journalRoute, body, "", key, "req-post-replay"))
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
	if got := journalIDsForSource(t, pool, companyID, "manual", sourceID); len(got) != 1 {
		t.Fatalf("journals after replay = %v, want 1", got)
	}

	read := httptest.NewRecorder()
	mux.ServeHTTP(read, ledgerIntegrationRequest(scope, http.MethodGet, location, "", "", "req-get"))
	if read.Code != http.StatusOK {
		t.Fatalf("get journal status = %d, want 200: %s", read.Code, read.Body.String())
	}
	if got := read.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("get journal etag = %q, want \"v1\"", got)
	}
	var journal struct {
		ID    string `json:"id"`
		Lines []struct {
			AccountID   string `json:"account_id"`
			DebitMinor  int64  `json:"debit_minor"`
			CreditMinor int64  `json:"credit_minor"`
			Currency    string `json:"currency"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(read.Body.Bytes(), &journal); err != nil {
		t.Fatalf("journal body is not JSON: %v", err)
	}
	if journal.ID != journalID || len(journal.Lines) != 2 {
		t.Fatalf("journal = %+v", journal)
	}
	if journal.Lines[0].DebitMinor != 1000 || journal.Lines[1].CreditMinor != 1000 {
		t.Fatalf("journal lines = %+v", journal.Lines)
	}
	if journal.Lines[0].Currency != "IDR" {
		t.Fatalf("journal currency = %q", journal.Lines[0].Currency)
	}

	duplicate := httptest.NewRecorder()
	mux.ServeHTTP(duplicate, ledgerPostRequest(scope, journalRoute, body, "", "it-"+ids.New().New(), "req-post-duplicate"))
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate source status = %d, want 409: %s", duplicate.Code, duplicate.Body.String())
	}
	if got := problemCode(t, duplicate); got != "ledger.journal.source_conflict" {
		t.Fatalf("duplicate source code = %q", got)
	}
	if got := journalIDsForSource(t, pool, companyID, "manual", sourceID); len(got) != 1 {
		t.Fatalf("journals after duplicate = %v, want 1", got)
	}
}

func TestConcurrentJournalPostsRecordOneJournal(t *testing.T) {
	pool := testPool(t)
	mux := ledgerIntegrationMux(t, pool)
	companyID, facilityID := uniqueScope("journal-concurrent")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cashID := createIntegrationAccount(t, mux, scope, "1000", "asset")
	revenueID := createIntegrationAccount(t, mux, scope, "4000", "revenue")
	openIntegrationPeriod(t, mux, scope, "2026-11")

	sourceID := "manual-" + ids.New().New()
	body := journalJSON("2026-11", "manual", sourceID, cashID, revenueID)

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
			mux.ServeHTTP(recorder, ledgerPostRequest(scope, journalRoute, body, "",
				"it-"+ids.New().New(), fmt.Sprintf("req-post-%d", position)))
			recorders[position] = recorder
		}(position)
	}
	close(start)
	group.Wait()

	locations := make(map[string]bool, writers)
	conflicts := 0
	for position, recorder := range recorders {
		switch recorder.Code {
		case http.StatusCreated:
			locations[recorder.Header().Get("Location")] = true
		case http.StatusConflict:
			conflicts++
			if got := problemCode(t, recorder); got != "ledger.journal.source_conflict" {
				t.Fatalf("writer %d code = %q, want ledger.journal.source_conflict", position, got)
			}
		default:
			t.Fatalf("writer %d status = %d: %s", position, recorder.Code, recorder.Body.String())
		}
	}
	if len(locations) != 1 {
		t.Fatalf("distinct journals = %d, want 1", len(locations))
	}
	if conflicts != writers-1 {
		t.Fatalf("conflicts = %d, want %d", conflicts, writers-1)
	}
	if got := journalIDsForSource(t, pool, companyID, "manual", sourceID); len(got) != 1 {
		t.Fatalf("journals after concurrent posts = %v, want 1", got)
	}
}

// TestClosePeriodThroughShell drives period close over the real shell: a close
// returns the new ETag and no body, a replay stays stable, a stale close is 412,
// and a journal posted into the closed period is refused.
func TestClosePeriodThroughShell(t *testing.T) {
	pool := testPool(t)
	mux := ledgerIntegrationMux(t, pool)
	companyID, facilityID := uniqueScope("period-close-http")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cashID := createIntegrationAccount(t, mux, scope, "1000", "asset")
	revenueID := createIntegrationAccount(t, mux, scope, "4000", "revenue")
	openIntegrationPeriod(t, mux, scope, "2026-11")
	closeURL := periodRoute + "/2026-11/close"
	key := "it-" + ids.New().New()

	closed := httptest.NewRecorder()
	mux.ServeHTTP(closed, ledgerPostRequest(scope, closeURL, "", `"v1"`, key, "req-close"))
	if closed.Code != http.StatusOK {
		t.Fatalf("close status = %d, want 200: %s", closed.Code, closed.Body.String())
	}
	if got := closed.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("close etag = %q, want \"v2\"", got)
	}
	if closed.Body.Len() != 0 {
		t.Fatalf("close body = %q, want empty", closed.Body.String())
	}

	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, ledgerPostRequest(scope, closeURL, "", `"v1"`, key, "req-close-replay"))
	if replay.Code != http.StatusOK {
		t.Fatalf("close replay status = %d, want 200: %s", replay.Code, replay.Body.String())
	}
	if got := replay.Header().Get("ETag"); got != `"v2"` {
		t.Fatalf("close replay etag = %q, want \"v2\"", got)
	}
	if got := replay.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("close replay Idempotency-Replayed = %q, want true", got)
	}

	stale := httptest.NewRecorder()
	mux.ServeHTTP(stale, ledgerPostRequest(scope, closeURL, "", `"v1"`, "it-"+ids.New().New(), "req-close-stale"))
	if stale.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale close status = %d, want 412: %s", stale.Code, stale.Body.String())
	}
	if got := problemCode(t, stale); got != "ledger.period.version_conflict" {
		t.Fatalf("stale close code = %q", got)
	}

	post := httptest.NewRecorder()
	mux.ServeHTTP(post, ledgerPostRequest(scope, journalRoute,
		journalJSON("2026-11", "manual", "manual-"+ids.New().New(), cashID, revenueID),
		"", "it-"+ids.New().New(), "req-post-closed"))
	if post.Code != http.StatusConflict {
		t.Fatalf("post after close status = %d, want 409: %s", post.Code, post.Body.String())
	}
	if got := problemCode(t, post); got != "ledger.period.closed" {
		t.Fatalf("post after close code = %q", got)
	}
}
