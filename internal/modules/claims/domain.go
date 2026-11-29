package claims

import (
	"time"

	"github.com/ivannau/hygieia-erp/internal/kit/temporal"
)

// Status is where a claim sits in the submission and adjudication lifecycle.
type Status string

// The declared claim lifecycle. Draft is editable, submitted is frozen pending
// the payer's decision, and accepted, rejected, and void are terminal.
const (
	// StatusDraft is editable: lines and diagnoses may change.
	StatusDraft Status = "draft"
	// StatusSubmitted is frozen and awaiting the payer's decision.
	StatusSubmitted Status = "submitted"
	// StatusAccepted is terminal: the payer approved the claim.
	StatusAccepted Status = "accepted"
	// StatusRejected is terminal: the payer refused the claim.
	StatusRejected Status = "rejected"
	// StatusVoid is terminal and reachable only from draft.
	StatusVoid Status = "void"
)

// Valid reports whether the status is one of the declared lifecycle states.
func (s Status) Valid() bool {
	switch s {
	case StatusDraft, StatusSubmitted, StatusAccepted, StatusRejected, StatusVoid:
		return true
	default:
		return false
	}
}

// Decision is the payer's adjudication of a submitted claim.
type Decision string

// The declared adjudication outcomes. Accepted carries an approved amount and
// rejected carries none; both are terminal.
const (
	// DecisionAccepted is the payer approving the claim.
	DecisionAccepted Decision = "accepted"
	// DecisionRejected is the payer refusing the claim.
	DecisionRejected Decision = "rejected"
)

// Valid reports whether the decision is one of the declared outcomes.
func (d Decision) Valid() bool {
	return d == DecisionAccepted || d == DecisionRejected
}

// Status returns the terminal claim status the decision records.
func (d Decision) Status() Status {
	if d == DecisionAccepted {
		return StatusAccepted
	}
	if d == DecisionRejected {
		return StatusRejected
	}
	return ""
}

// Claim is one aggregate: a header, its lines, and its coded diagnoses. Every
// write loads and mutates it inside one transaction owned by the HTTP shell; the
// module never opens a transaction.
type Claim struct {
	ID             string
	Version        int64
	CompanyID      string
	FacilityID     string
	PatientPartyID string
	PayerCode      string
	PayerMemberRef string
	ServiceStart   temporal.Date
	ServiceEnd     temporal.Date
	Currency       string
	ClaimedMinor   int64
	ApprovedMinor  *int64
	Status         Status
	PayerClaimRef  string
	SubmittedAt    *time.Time
	DecidedAt      *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
	Lines          []ClaimLine
	Diagnoses      []ClaimDiagnosis
}

// ClaimLine is one coded billable item on a claim. Amounts are integer minor
// units in the line currency, which must equal the claim currency.
type ClaimLine struct {
	ID          string
	Version     int64
	ClaimID     string
	LineNo      int
	CodeSystem  string
	Code        string
	AmountMinor int64
	Currency    string
	SourceRef   string
	CreatedAt   time.Time
}

// ClaimDiagnosis is one billing diagnosis code: a system and a code, with no
// narrative, result, note, or attachment.
type ClaimDiagnosis struct {
	ID        string
	Version   int64
	ClaimID   string
	System    string
	Code      string
	Sequence  int
	Primary   bool
	CreatedAt time.Time
}

// DiagnosisSet is one claim's coded diagnoses together with the claim header
// version that guards them. The claim version is the entity tag for both the
// diagnosis read and the diagnosis write; a diagnosis replacement bumps it.
type DiagnosisSet struct {
	ClaimID   string
	Version   int64
	Diagnoses []ClaimDiagnosis
}
