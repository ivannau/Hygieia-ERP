//go:build integration

package ledger

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/config"
	"github.com/ivannau/hygieia-erp/internal/kernel/errs"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/platform/postgres"
)

func testPool(t *testing.T) *postgres.Pool {
	t.Helper()
	dsn := config.Load(os.Environ()).String("ERP_TEST_DSN", "")
	if dsn == "" {
		t.Skip("ERP_TEST_DSN is not set; integration tests need a migrated database")
	}
	pool, err := postgres.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// uniqueScope returns a tenant pair no other test run shares. Posted journals
// are append-only and are never deleted, so every integration test writes under
// its own random company and leaves its rows in place.
func uniqueScope(name string) (string, string) {
	generator := ids.New()
	return "company-" + name + "-" + generator.New(), "facility-" + name + "-" + generator.New()
}

// runTx runs one unit of work in a real transaction, as the HTTP shell does.
func runTx(pool *postgres.Pool, fn func(ctx context.Context, q postgres.Querier) error) error {
	return postgres.NewTxManager(pool).Run(context.Background(), postgres.ReadCommitted, fn)
}

// createAccount inserts one account through the repository.
func createAccount(t *testing.T, pool *postgres.Pool, repository *Repository, companyID, code string, kind AccountKind) *Account {
	t.Helper()
	account := &Account{
		ID:        ids.New().New(),
		CompanyID: companyID,
		Code:      code,
		Name:      "Account " + code,
		Kind:      kind,
	}
	if err := repository.CreateAccount(context.Background(), pool.Querier(), account); err != nil {
		t.Fatalf("create account %s: %v", code, err)
	}
	return account
}

// openPeriod opens one fiscal period through the service.
func openPeriod(t *testing.T, pool *postgres.Pool, service *Service, scope contracts.TenantScope, period string) *FiscalPeriod {
	t.Helper()
	opened, err := service.OpenFiscalPeriod(context.Background(), pool.Querier(), scope, period)
	if err != nil {
		t.Fatalf("open period %s: %v", period, err)
	}
	return opened
}

// balancedLines posts 1000 IDR from one account to another.
func balancedLines(debitAccountID, creditAccountID string) []JournalLineInput {
	return []JournalLineInput{
		{AccountID: debitAccountID, DebitMinor: 1000, Currency: "IDR"},
		{AccountID: creditAccountID, CreditMinor: 1000, Currency: "IDR"},
	}
}

// postJournal posts one journal in a real transaction, as the HTTP shell does.
func postJournal(t *testing.T, pool *postgres.Pool, service *Service, scope contracts.TenantScope, input JournalInput) (*Journal, error) {
	t.Helper()
	var journal *Journal
	err := runTx(pool, func(ctx context.Context, q postgres.Querier) error {
		var postErr error
		journal, postErr = service.PostJournal(ctx, q, scope, input)
		return postErr
	})
	return journal, err
}

// closePeriod closes one fiscal period in a real transaction.
func closePeriod(t *testing.T, pool *postgres.Pool, service *Service, scope contracts.TenantScope, period string, version int64) (int64, error) {
	t.Helper()
	var closed int64
	err := runTx(pool, func(ctx context.Context, q postgres.Querier) error {
		var closeErr error
		closed, closeErr = service.CloseFiscalPeriod(ctx, q, scope, period, version)
		return closeErr
	})
	return closed, err
}

// journalIDsForPeriod lists the journal identifiers posted into one period.
func journalIDsForPeriod(t *testing.T, pool *postgres.Pool, companyID, period string) []string {
	t.Helper()
	rows, err := pool.Querier().Query(context.Background(), `
		select id from ledger.journal
		 where company_id = $1 and period = $2`, companyID, period)
	if err != nil {
		t.Fatalf("list journal ids: %v", err)
	}
	defer rows.Close()
	var identifiers []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan journal id: %v", err)
		}
		identifiers = append(identifiers, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list journal ids: %v", err)
	}
	return identifiers
}

// journalIDsForSource lists the journal identifiers recorded for one source
// reference.
func journalIDsForSource(t *testing.T, pool *postgres.Pool, companyID, source, sourceID string) []string {
	t.Helper()
	rows, err := pool.Querier().Query(context.Background(), `
		select id from ledger.journal
		 where company_id = $1 and source = $2 and source_id = $3`, companyID, source, sourceID)
	if err != nil {
		t.Fatalf("list journal ids by source: %v", err)
	}
	defer rows.Close()
	var identifiers []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan journal id: %v", err)
		}
		identifiers = append(identifiers, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list journal ids by source: %v", err)
	}
	return identifiers
}

// accountIDsForCode lists the account identifiers recorded for one company
// code.
func accountIDsForCode(t *testing.T, pool *postgres.Pool, companyID, code string) []string {
	t.Helper()
	rows, err := pool.Querier().Query(context.Background(), `
		select id from ledger.account
		 where company_id = $1 and code = $2`, companyID, code)
	if err != nil {
		t.Fatalf("list account ids: %v", err)
	}
	defer rows.Close()
	var identifiers []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan account id: %v", err)
		}
		identifiers = append(identifiers, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list account ids: %v", err)
	}
	return identifiers
}

func TestAccountLifecycle(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, _ := uniqueScope("account")
	otherCompanyID, _ := uniqueScope("account-other")

	account := createAccount(t, pool, repository, companyID, "1000", AccountAsset)
	if account.Version != 1 {
		t.Fatalf("version = %d, want 1", account.Version)
	}
	if account.CreatedAt.IsZero() {
		t.Fatal("created_at is zero")
	}

	loaded, err := repository.GetAccount(ctx, pool.Querier(), companyID, account.ID)
	if err != nil {
		t.Fatalf("get account: %v", err)
	}
	if loaded.Code != "1000" || loaded.Name != account.Name || loaded.Kind != AccountAsset || loaded.Version != 1 {
		t.Fatalf("loaded = %+v", loaded)
	}

	accounts, err := repository.ListAccounts(ctx, pool.Querier(), companyID, 10, "", "")
	if err != nil {
		t.Fatalf("list accounts: %v", err)
	}
	if len(accounts) != 1 || accounts[0].ID != account.ID {
		t.Fatalf("accounts = %+v", accounts)
	}

	duplicate := &Account{ID: ids.New().New(), CompanyID: companyID, Code: "1000", Name: "Duplicate", Kind: AccountAsset}
	err = repository.CreateAccount(ctx, pool.Querier(), duplicate)
	if !errors.Is(err, ErrAccountCodeConflict) {
		t.Fatalf("duplicate code err = %v, want ErrAccountCodeConflict", err)
	}
	var classified *errs.Error
	if !errors.As(err, &classified) || classified.Code != "ledger.account.code_conflict" {
		t.Fatalf("duplicate code = %v, want ledger.account.code_conflict", classified)
	}

	// The code is unique per company, not globally.
	createAccount(t, pool, repository, otherCompanyID, "1000", AccountAsset)

	if _, err := repository.GetAccount(ctx, pool.Querier(), otherCompanyID, account.ID); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("cross-tenant get err = %v, want ErrAccountNotFound", err)
	}
	other, err := repository.ListAccounts(ctx, pool.Querier(), otherCompanyID, 10, "", "")
	if err != nil {
		t.Fatalf("cross-tenant list: %v", err)
	}
	if len(other) != 1 || other[0].Code != "1000" {
		t.Fatalf("cross-tenant list = %+v", other)
	}
}

func TestAccountListKeysetPagination(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	ctx := context.Background()
	companyID, _ := uniqueScope("account-keyset")

	for index := 0; index < 5; index++ {
		createAccount(t, pool, repository, companyID, fmt.Sprintf("10%02d", index), AccountAsset)
	}

	seen := make([]Account, 0, 5)
	afterCode, afterID := "", ""
	for page := 0; page < 4; page++ {
		values, err := repository.ListAccounts(ctx, pool.Querier(), companyID, 2, afterCode, afterID)
		if err != nil {
			t.Fatalf("list page %d: %v", page, err)
		}
		if len(values) == 0 {
			break
		}
		seen = append(seen, values...)
		last := values[len(values)-1]
		afterCode, afterID = last.Code, last.ID
	}
	if len(seen) != 5 {
		t.Fatalf("listed %d accounts, want 5", len(seen))
	}
	for index, account := range seen {
		if index == 0 {
			continue
		}
		previous := seen[index-1]
		if account.Code < previous.Code {
			t.Fatalf("accounts are not ordered by code: %q after %q", account.Code, previous.Code)
		}
		if account.Code == previous.Code && account.ID <= previous.ID {
			t.Fatalf("ties are not ordered by id: %q then %q", previous.ID, account.ID)
		}
	}
}

func TestFiscalPeriodLifecycle(t *testing.T) {
	pool := testPool(t)
	service := NewService(NewRepository(), pool.Querier(), ids.New())
	ctx := context.Background()
	companyID, facilityID := uniqueScope("period")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	otherCompanyID, otherFacilityID := uniqueScope("period-other")
	otherScope := contracts.TenantScope{CompanyID: otherCompanyID, FacilityID: otherFacilityID}

	opened := openPeriod(t, pool, service, scope, "2026-11")
	if opened.Version != 1 || opened.Status != PeriodOpen || opened.ClosedAt != nil {
		t.Fatalf("opened = %+v", opened)
	}
	loaded, err := service.GetFiscalPeriod(ctx, scope, "2026-11")
	if err != nil {
		t.Fatalf("get period: %v", err)
	}
	if loaded.CompanyID != companyID || loaded.Period != "2026-11" || loaded.Status != PeriodOpen {
		t.Fatalf("loaded = %+v", loaded)
	}
	periods, err := service.ListFiscalPeriods(ctx, scope, 10, "")
	if err != nil {
		t.Fatalf("list periods: %v", err)
	}
	if len(periods) != 1 || periods[0].Period != "2026-11" {
		t.Fatalf("periods = %+v", periods)
	}

	if _, err := service.OpenFiscalPeriod(ctx, pool.Querier(), scope, "2026-11"); !errors.Is(err, ErrPeriodExists) {
		t.Fatalf("duplicate open err = %v, want ErrPeriodExists", err)
	}

	closed, err := closePeriod(t, pool, service, scope, "2026-11", 1)
	if err != nil {
		t.Fatalf("close period: %v", err)
	}
	if closed != 2 {
		t.Fatalf("closed version = %d, want 2", closed)
	}
	final, err := service.GetFiscalPeriod(ctx, scope, "2026-11")
	if err != nil {
		t.Fatalf("get closed period: %v", err)
	}
	if final.Status != PeriodClosed || final.Version != 2 || final.ClosedAt == nil {
		t.Fatalf("closed period = %+v", final)
	}

	if _, err := closePeriod(t, pool, service, scope, "2026-11", 1); !errors.Is(err, ErrPeriodVersionConflict) {
		t.Fatalf("stale close err = %v, want ErrPeriodVersionConflict", err)
	}
	if _, err := closePeriod(t, pool, service, scope, "2026-11", 2); !errors.Is(err, ErrPeriodClosed) {
		t.Fatalf("current closed err = %v, want ErrPeriodClosed", err)
	}
	if _, err := closePeriod(t, pool, service, scope, "2026-12", 1); !errors.Is(err, ErrPeriodNotFound) {
		t.Fatalf("absent close err = %v, want ErrPeriodNotFound", err)
	}

	if _, err := service.GetFiscalPeriod(ctx, otherScope, "2026-11"); !errors.Is(err, ErrPeriodNotFound) {
		t.Fatalf("cross-tenant get err = %v, want ErrPeriodNotFound", err)
	}
	otherPeriods, err := service.ListFiscalPeriods(ctx, otherScope, 10, "")
	if err != nil {
		t.Fatalf("cross-tenant list: %v", err)
	}
	if len(otherPeriods) != 0 {
		t.Fatalf("cross-tenant list = %+v, want empty", otherPeriods)
	}
	if _, err := closePeriod(t, pool, service, otherScope, "2026-11", 1); !errors.Is(err, ErrPeriodNotFound) {
		t.Fatalf("cross-tenant close err = %v, want ErrPeriodNotFound", err)
	}
}

func TestFiscalPeriodListKeysetPagination(t *testing.T) {
	pool := testPool(t)
	service := NewService(NewRepository(), pool.Querier(), ids.New())
	ctx := context.Background()
	companyID, facilityID := uniqueScope("period-keyset")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	for _, period := range []string{"2026-01", "2026-02", "2026-03", "2026-04", "2026-05"} {
		openPeriod(t, pool, service, scope, period)
	}

	seen := make([]string, 0, 5)
	afterPeriod := ""
	for page := 0; page < 4; page++ {
		values, err := service.ListFiscalPeriods(ctx, scope, 2, afterPeriod)
		if err != nil {
			t.Fatalf("list page %d: %v", page, err)
		}
		if len(values) == 0 {
			break
		}
		for _, value := range values {
			seen = append(seen, value.Period)
		}
		afterPeriod = values[len(values)-1].Period
	}
	want := []string{"2026-01", "2026-02", "2026-03", "2026-04", "2026-05"}
	if len(seen) != len(want) {
		t.Fatalf("listed %v, want %v", seen, want)
	}
	for index := range want {
		if seen[index] != want[index] {
			t.Fatalf("listed %v, want %v", seen, want)
		}
	}
}

func TestJournalPosting(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	service := NewService(repository, pool.Querier(), ids.New())
	ctx := context.Background()
	companyID, facilityID := uniqueScope("journal")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cash := createAccount(t, pool, repository, companyID, "1000", AccountAsset)
	revenue := createAccount(t, pool, repository, companyID, "4000", AccountRevenue)
	openPeriod(t, pool, service, scope, "2026-11")

	sourceID := "manual-" + ids.New().New()
	journal, err := postJournal(t, pool, service, scope, JournalInput{
		Period:   "2026-11",
		Source:   "manual",
		SourceID: sourceID,
		Lines:    balancedLines(cash.ID, revenue.ID),
	})
	if err != nil {
		t.Fatalf("post journal: %v", err)
	}
	if journal.ID == "" || journal.PostedAt.IsZero() {
		t.Fatalf("posted journal = %+v", journal)
	}
	if journal.CompanyID != companyID || journal.FacilityID != facilityID || journal.Period != "2026-11" {
		t.Fatalf("posted journal scope = %+v", journal)
	}

	loaded, err := repository.GetJournal(ctx, pool.Querier(), companyID, facilityID, journal.ID)
	if err != nil {
		t.Fatalf("get journal: %v", err)
	}
	if loaded.Source != "manual" || loaded.SourceID != sourceID || len(loaded.Lines) != 2 {
		t.Fatalf("loaded = %+v", loaded)
	}
	debit, credit := 0, 0
	for _, line := range loaded.Lines {
		debit += int(line.DebitMinor)
		credit += int(line.CreditMinor)
		if line.Currency != "IDR" || line.JournalID != journal.ID {
			t.Fatalf("line = %+v", line)
		}
	}
	if debit != 1000 || credit != 1000 {
		t.Fatalf("posted totals = %d/%d, want 1000/1000", debit, credit)
	}

	secondSourceID := "manual-" + ids.New().New()
	if _, err := postJournal(t, pool, service, scope, JournalInput{
		Period:   "2026-11",
		Source:   "manual",
		SourceID: secondSourceID,
		Lines:    balancedLines(revenue.ID, cash.ID),
	}); err != nil {
		t.Fatalf("post second journal: %v", err)
	}

	journals, err := service.ListJournals(ctx, scope, 10, "", "")
	if err != nil {
		t.Fatalf("list journals: %v", err)
	}
	if len(journals) != 2 {
		t.Fatalf("journals = %+v, want 2", journals)
	}
	if journals[0].PostedAt.Before(journals[1].PostedAt) {
		t.Fatalf("journals are not newest first: %+v", journals)
	}
}

func TestJournalListKeysetPagination(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	service := NewService(repository, pool.Querier(), ids.New())
	ctx := context.Background()
	companyID, facilityID := uniqueScope("journal-keyset")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cash := createAccount(t, pool, repository, companyID, "1000", AccountAsset)
	revenue := createAccount(t, pool, repository, companyID, "4000", AccountRevenue)
	openPeriod(t, pool, service, scope, "2026-11")

	created := make(map[string]bool, 3)
	for index := 0; index < 3; index++ {
		journal, err := postJournal(t, pool, service, scope, JournalInput{
			Period:   "2026-11",
			Source:   "manual",
			SourceID: fmt.Sprintf("manual-%d-%s", index, ids.New().New()),
			Lines:    balancedLines(cash.ID, revenue.ID),
		})
		if err != nil {
			t.Fatalf("post journal %d: %v", index, err)
		}
		created[journal.ID] = true
	}

	firstPage, err := service.ListJournals(ctx, scope, 2, "", "")
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(firstPage) != 2 {
		t.Fatalf("first page = %d journals, want 2", len(firstPage))
	}
	seen := make(map[string]bool, len(firstPage))
	for _, journal := range firstPage {
		if !created[journal.ID] {
			t.Fatalf("first page returned a foreign journal %q", journal.ID)
		}
		seen[journal.ID] = true
	}
	last := firstPage[len(firstPage)-1]
	afterPostedAt := last.PostedAt.UTC().Format(time.RFC3339Nano)

	secondPage, err := service.ListJournals(ctx, scope, 2, afterPostedAt, last.ID)
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(secondPage) != 1 {
		t.Fatalf("second page = %d journals, want 1", len(secondPage))
	}
	next := secondPage[0]
	if seen[next.ID] {
		t.Fatalf("second page repeats journal %q from the first page", next.ID)
	}
	if next.PostedAt.After(last.PostedAt) {
		t.Fatalf("second page is not ordered after the cursor: %v after %v", next.PostedAt, last.PostedAt)
	}
	if next.PostedAt.Equal(last.PostedAt) && next.ID >= last.ID {
		t.Fatalf("tie is not ordered by id descending: %q then %q", last.ID, next.ID)
	}

	// The returned (posted_at, id) tuple is exclusive: re-reading from the last
	// returned row yields nothing.
	tail, err := service.ListJournals(ctx, scope, 2, next.PostedAt.UTC().Format(time.RFC3339Nano), next.ID)
	if err != nil {
		t.Fatalf("tail page: %v", err)
	}
	if len(tail) != 0 {
		t.Fatalf("tail page = %+v, want empty", tail)
	}
}

func TestJournalRejectsUnbalancedPosting(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	service := NewService(repository, pool.Querier(), ids.New())
	companyID, facilityID := uniqueScope("journal-unbalanced")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cash := createAccount(t, pool, repository, companyID, "1000", AccountAsset)
	revenue := createAccount(t, pool, repository, companyID, "4000", AccountRevenue)
	openPeriod(t, pool, service, scope, "2026-11")

	sourceID := "manual-" + ids.New().New()
	_, err := postJournal(t, pool, service, scope, JournalInput{
		Period:   "2026-11",
		Source:   "manual",
		SourceID: sourceID,
		Lines: []JournalLineInput{
			{AccountID: cash.ID, DebitMinor: 1000, Currency: "IDR"},
			{AccountID: revenue.ID, CreditMinor: 900, Currency: "IDR"},
		},
	})
	if got := declaredCode(err); got != "ledger.validation_failed" {
		t.Fatalf("unbalanced err = %v, code = %q, want ledger.validation_failed", err, got)
	}
	if got := journalIDsForPeriod(t, pool, companyID, "2026-11"); len(got) != 0 {
		t.Fatalf("journals posted after a rejected balance: %v", got)
	}
}

func TestJournalRejectsForeignAccount(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	service := NewService(repository, pool.Querier(), ids.New())
	companyID, facilityID := uniqueScope("journal-foreign")
	otherCompanyID, _ := uniqueScope("journal-foreign-other")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cash := createAccount(t, pool, repository, companyID, "1000", AccountAsset)
	revenue := createAccount(t, pool, repository, companyID, "4000", AccountRevenue)
	foreign := createAccount(t, pool, repository, otherCompanyID, "1000", AccountAsset)
	openPeriod(t, pool, service, scope, "2026-11")

	sourceID := "manual-" + ids.New().New()
	_, err := postJournal(t, pool, service, scope, JournalInput{
		Period:   "2026-11",
		Source:   "manual",
		SourceID: sourceID,
		Lines: []JournalLineInput{
			{AccountID: cash.ID, DebitMinor: 1000, Currency: "IDR"},
			{AccountID: foreign.ID, CreditMinor: 1000, Currency: "IDR"},
		},
	})
	if got := declaredCode(err); got != "ledger.journal.account_not_found" {
		t.Fatalf("foreign account err = %v, code = %q, want ledger.journal.account_not_found", err, got)
	}
	if fields := fieldFailures(err); len(fields) != 1 || fields[0].Pointer != "/lines/1/account_id" {
		t.Fatalf("foreign account fields = %+v", fields)
	}
	if got := journalIDsForPeriod(t, pool, companyID, "2026-11"); len(got) != 0 {
		t.Fatalf("journals posted for a foreign account: %v", got)
	}

	// A journal naming only accounts of its own company still posts.
	if _, err := postJournal(t, pool, service, scope, JournalInput{
		Period:   "2026-11",
		Source:   "manual",
		SourceID: "manual-" + ids.New().New(),
		Lines:    balancedLines(cash.ID, revenue.ID),
	}); err != nil {
		t.Fatalf("post own journal: %v", err)
	}
}

func TestJournalDuplicateSourceConflict(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	service := NewService(repository, pool.Querier(), ids.New())
	companyID, facilityID := uniqueScope("journal-duplicate")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cash := createAccount(t, pool, repository, companyID, "1000", AccountAsset)
	revenue := createAccount(t, pool, repository, companyID, "4000", AccountRevenue)
	openPeriod(t, pool, service, scope, "2026-11")

	sourceID := "manual-" + ids.New().New()
	input := JournalInput{Period: "2026-11", Source: "manual", SourceID: sourceID, Lines: balancedLines(cash.ID, revenue.ID)}
	if _, err := postJournal(t, pool, service, scope, input); err != nil {
		t.Fatalf("first post: %v", err)
	}
	_, err := postJournal(t, pool, service, scope, input)
	if !errors.Is(err, ErrJournalSourceConflict) {
		t.Fatalf("duplicate source err = %v, want ErrJournalSourceConflict", err)
	}
	var classified *errs.Error
	if !errors.As(err, &classified) || classified.Code != "ledger.journal.source_conflict" {
		t.Fatalf("duplicate source code = %v, want ledger.journal.source_conflict", classified)
	}
	if got := journalIDsForSource(t, pool, companyID, "manual", sourceID); len(got) != 1 {
		t.Fatalf("journals for source = %v, want 1", got)
	}
}

func TestJournalRequiresOpenPeriod(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	service := NewService(repository, pool.Querier(), ids.New())
	companyID, facilityID := uniqueScope("journal-period")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cash := createAccount(t, pool, repository, companyID, "1000", AccountAsset)
	revenue := createAccount(t, pool, repository, companyID, "4000", AccountRevenue)
	openPeriod(t, pool, service, scope, "2026-11")

	input := JournalInput{Period: "2026-11", Source: "manual", SourceID: "manual-" + ids.New().New(), Lines: balancedLines(cash.ID, revenue.ID)}
	if _, err := postJournal(t, pool, service, scope, input); err != nil {
		t.Fatalf("post before close: %v", err)
	}
	if _, err := closePeriod(t, pool, service, scope, "2026-11", 1); err != nil {
		t.Fatalf("close: %v", err)
	}
	afterClose := JournalInput{Period: "2026-11", Source: "manual", SourceID: "manual-" + ids.New().New(), Lines: balancedLines(cash.ID, revenue.ID)}
	if _, err := postJournal(t, pool, service, scope, afterClose); !errors.Is(err, ErrPeriodClosed) {
		t.Fatalf("post after close err = %v, want ErrPeriodClosed", err)
	}
	if got := journalIDsForPeriod(t, pool, companyID, "2026-11"); len(got) != 1 {
		t.Fatalf("journals in period = %v, want 1", got)
	}

	absent := JournalInput{Period: "2027-01", Source: "manual", SourceID: "manual-" + ids.New().New(), Lines: balancedLines(cash.ID, revenue.ID)}
	if _, err := postJournal(t, pool, service, scope, absent); !errors.Is(err, ErrPeriodNotFound) {
		t.Fatalf("post absent period err = %v, want ErrPeriodNotFound", err)
	}
}

func TestJournalCrossTenantIsolation(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	service := NewService(repository, pool.Querier(), ids.New())
	ctx := context.Background()
	companyID, facilityID := uniqueScope("journal-tenant")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	otherCompanyID, otherFacilityID := uniqueScope("journal-tenant-other")
	otherScope := contracts.TenantScope{CompanyID: otherCompanyID, FacilityID: otherFacilityID}
	cash := createAccount(t, pool, repository, companyID, "1000", AccountAsset)
	revenue := createAccount(t, pool, repository, companyID, "4000", AccountRevenue)
	openPeriod(t, pool, service, scope, "2026-11")
	journal, err := postJournal(t, pool, service, scope, JournalInput{
		Period:   "2026-11",
		Source:   "manual",
		SourceID: "manual-" + ids.New().New(),
		Lines:    balancedLines(cash.ID, revenue.ID),
	})
	if err != nil {
		t.Fatalf("post: %v", err)
	}

	if _, err := repository.GetJournal(ctx, pool.Querier(), otherCompanyID, otherFacilityID, journal.ID); !errors.Is(err, ErrJournalNotFound) {
		t.Fatalf("cross-tenant get err = %v, want ErrJournalNotFound", err)
	}
	other, err := service.ListJournals(ctx, otherScope, 10, "", "")
	if err != nil {
		t.Fatalf("cross-tenant list: %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("cross-tenant list = %+v, want empty", other)
	}
	own, err := service.ListJournals(ctx, scope, 10, "", "")
	if err != nil {
		t.Fatalf("own list: %v", err)
	}
	if len(own) != 1 || own[0].ID != journal.ID {
		t.Fatalf("own list = %+v", own)
	}
}

// TestCloseConcurrentAppliesOnce runs concurrent closers at the same current
// version: exactly one wins and the rest report a stale precondition.
func TestCloseConcurrentAppliesOnce(t *testing.T) {
	pool := testPool(t)
	service := NewService(NewRepository(), pool.Querier(), ids.New())
	companyID, facilityID := uniqueScope("close-concurrent")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	openPeriod(t, pool, service, scope, "2026-11")

	const writers = 8
	results := make([]error, writers)
	versions := make([]int64, writers)
	var group sync.WaitGroup
	start := make(chan struct{})
	for position := 0; position < writers; position++ {
		group.Add(1)
		go func(position int) {
			defer group.Done()
			<-start
			versions[position], results[position] = closePeriod(t, pool, service, scope, "2026-11", 1)
		}(position)
	}
	close(start)
	group.Wait()

	winner := -1
	conflicted := 0
	for position, err := range results {
		switch {
		case err == nil:
			winner = position
		case errors.Is(err, ErrPeriodVersionConflict):
			conflicted++
		default:
			t.Fatalf("closer %d error = %v", position, err)
		}
	}
	if winner < 0 {
		t.Fatal("no closer succeeded")
	}
	if versions[winner] != 2 {
		t.Fatalf("winner version = %d, want 2", versions[winner])
	}
	if conflicted != writers-1 {
		t.Fatalf("conflicted = %d, want %d", conflicted, writers-1)
	}

	final, err := service.GetFiscalPeriod(context.Background(), scope, "2026-11")
	if err != nil {
		t.Fatalf("get period: %v", err)
	}
	if final.Status != PeriodClosed || final.Version != 2 || final.ClosedAt == nil {
		t.Fatalf("final period = %+v", final)
	}
}

// TestClosePeriodWaitsForRowLock proves CloseFiscalPeriod itself takes the fiscal
// period row lock: another transaction holding that row makes the close wait, and
// the adapter reports the bounded lock timeout. The holder changes no data.
func TestClosePeriodWaitsForRowLock(t *testing.T) {
	pool := testPool(t)
	service := NewService(NewRepository(), pool.Querier(), ids.New())
	ctx := context.Background()
	companyID, facilityID := uniqueScope("close-lock")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	openPeriod(t, pool, service, scope, "2026-11")

	held := make(chan struct{})
	release := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- runTx(pool, func(ctx context.Context, q postgres.Querier) error {
			var status FiscalPeriodStatus
			if err := q.QueryRow(ctx, `
				select status from ledger.fiscal_period
				 where company_id = $1 and period = $2
				   for update`, companyID, "2026-11").Scan(&status); err != nil {
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	select {
	case <-held:
	case err := <-holderDone:
		t.Fatalf("hold row lock: %v", err)
	}

	lockErr := runTx(pool, func(ctx context.Context, q postgres.Querier) error {
		if _, err := q.Exec(ctx, `set local lock_timeout = '250ms'`); err != nil {
			return err
		}
		_, err := service.CloseFiscalPeriod(ctx, q, scope, "2026-11", 1)
		return err
	})
	if !postgres.IsLockTimeout(lockErr) {
		t.Fatalf("close while the row is locked err = %v, want the adapter lock timeout", lockErr)
	}
	close(release)
	if err := <-holderDone; err != nil {
		t.Fatalf("release row lock: %v", err)
	}

	version, err := closePeriod(t, pool, service, scope, "2026-11", 1)
	if err != nil {
		t.Fatalf("close after the lock is released: %v", err)
	}
	if version != 2 {
		t.Fatalf("closed version = %d, want 2", version)
	}
	final, err := service.GetFiscalPeriod(ctx, scope, "2026-11")
	if err != nil {
		t.Fatalf("get period: %v", err)
	}
	if final.Status != PeriodClosed || final.Version != 2 {
		t.Fatalf("final period = %+v", final)
	}
}

// TestJournalPostAndCloseDoNotInterleave proves the TLA invariant NoPostAfterClose:
// a posting that starts while a close holds the period row waits for the lock
// and then observes the closed period instead of posting. The close holds the
// same row lock PostJournal takes before releasing the writers.
func TestJournalPostAndCloseDoNotInterleave(t *testing.T) {
	pool := testPool(t)
	repository := NewRepository()
	service := NewService(repository, pool.Querier(), ids.New())
	ctx := context.Background()
	companyID, facilityID := uniqueScope("post-close")
	scope := contracts.TenantScope{CompanyID: companyID, FacilityID: facilityID}
	cash := createAccount(t, pool, repository, companyID, "1000", AccountAsset)
	revenue := createAccount(t, pool, repository, companyID, "4000", AccountRevenue)
	openPeriod(t, pool, service, scope, "2026-11")

	locked := make(chan struct{})
	release := make(chan struct{})
	closeResult := make(chan error, 1)
	var closer sync.WaitGroup
	closer.Add(1)
	go func() {
		defer closer.Done()
		closeResult <- runTx(pool, func(ctx context.Context, q postgres.Querier) error {
			var status FiscalPeriodStatus
			if err := q.QueryRow(ctx, `
				select status from ledger.fiscal_period
				 where company_id = $1 and period = $2
				   for update`, companyID, "2026-11").Scan(&status); err != nil {
				return err
			}
			close(locked)
			<-release
			_, err := service.CloseFiscalPeriod(ctx, q, scope, "2026-11", 1)
			return err
		})
	}()
	select {
	case <-locked:
	case err := <-closeResult:
		t.Fatalf("lock period: %v", err)
	}

	const writers = 4
	postResults := make([]error, writers)
	var posters sync.WaitGroup
	for position := 0; position < writers; position++ {
		posters.Add(1)
		go func(position int) {
			defer posters.Done()
			_, postResults[position] = postJournal(t, pool, service, scope, JournalInput{
				Period:   "2026-11",
				Source:   "manual",
				SourceID: "manual-" + ids.New().New(),
				Lines:    balancedLines(cash.ID, revenue.ID),
			})
		}(position)
	}
	close(release)
	if err := <-closeResult; err != nil {
		t.Fatalf("close: %v", err)
	}
	posters.Wait()
	closer.Wait()

	for position, err := range postResults {
		if !errors.Is(err, ErrPeriodClosed) {
			t.Fatalf("poster %d error = %v, want ErrPeriodClosed", position, err)
		}
	}
	if got := journalIDsForPeriod(t, pool, companyID, "2026-11"); len(got) != 0 {
		t.Fatalf("journals posted after close: %v", got)
	}
	final, err := service.GetFiscalPeriod(ctx, scope, "2026-11")
	if err != nil {
		t.Fatalf("get period: %v", err)
	}
	if final.Status != PeriodClosed || final.Version != 2 {
		t.Fatalf("final period = %+v", final)
	}
}
