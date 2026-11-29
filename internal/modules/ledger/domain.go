package ledger

import "time"

// AccountKind is the accounting classification of a chart-of-accounts entry.
type AccountKind string

// The declared account kinds the chart of accounts accepts. The set matches the
// ledger.account kind check constraint.
const (
	// AccountAsset is a resource the company owns.
	AccountAsset AccountKind = "asset"
	// AccountLiability is an amount the company owes.
	AccountLiability AccountKind = "liability"
	// AccountEquity is the owners' residual interest.
	AccountEquity AccountKind = "equity"
	// AccountRevenue is income the company earns.
	AccountRevenue AccountKind = "revenue"
	// AccountExpense is a cost the company incurs.
	AccountExpense AccountKind = "expense"
)

// Valid reports whether the kind is one of the declared account kinds.
func (k AccountKind) Valid() bool {
	switch k {
	case AccountAsset, AccountLiability, AccountEquity, AccountRevenue, AccountExpense:
		return true
	default:
		return false
	}
}

// Account is one chart-of-accounts entry. The company comes from the tenant
// scope, never from the request, and the code is unique per company. Version is
// the entity tag a conditional request presents.
type Account struct {
	ID        string
	Version   int64
	CompanyID string
	Code      string
	Name      string
	Kind      AccountKind
	CreatedAt time.Time
}

// FiscalPeriodStatus is the posting state of one company-month.
type FiscalPeriodStatus string

// The declared fiscal period states. Open accepts postings; closed rejects them
// and records closed_at. Closed is terminal.
const (
	// PeriodOpen accepts journal postings.
	PeriodOpen FiscalPeriodStatus = "open"
	// PeriodClosed rejects journal postings.
	PeriodClosed FiscalPeriodStatus = "closed"
)

// CanClosePeriod reports whether the status allows a period close. Only an open
// period closes; a closed period is terminal.
func CanClosePeriod(status FiscalPeriodStatus) bool { return status == PeriodOpen }

// FiscalPeriod is one company-month that opens and closes journal posting. The
// company is part of the identity and comes from the tenant scope.
type FiscalPeriod struct {
	CompanyID string
	Period    string
	Status    FiscalPeriodStatus
	Version   int64
	ClosedAt  *time.Time
}

// Journal is an immutable, balanced set of lines posted to one open fiscal
// period. The company and facility come from the tenant scope. A journal is
// append-only: it is never updated and never deleted, so corrections are new
// reversing journals.
type Journal struct {
	ID         string
	CompanyID  string
	FacilityID string
	Period     string
	Source     string
	SourceID   string
	PostedAt   time.Time
	Lines      []JournalLine
}

// JournalLine is one debit or credit against an account of the same company.
// Exactly one of DebitMinor and CreditMinor is positive; the other is zero.
type JournalLine struct {
	ID          string
	JournalID   string
	AccountID   string
	DebitMinor  int64
	CreditMinor int64
	Currency    string
}
