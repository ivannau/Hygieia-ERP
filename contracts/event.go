package contracts

import (
	"context"
	"encoding/json"
	"time"
)

// Event is the envelope every cross-module fact travels in. Payloads stay thin:
// identifiers plus minimal facts, never a serialised aggregate, so a producer
// can change its internals without breaking its consumers.
type Event struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	Version       int             `json:"version"`
	OccurredAt    time.Time       `json:"occurred_at"`
	CompanyID     string          `json:"company_id"`
	FacilityID    string          `json:"facility_id"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	CausationID   string          `json:"causation_id,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

// Subscription is a module's declared interest in an event type. Delivery is
// at-least-once, so every handler must be idempotent.
type Subscription struct {
	EventType string
	Handle    func(ctx context.Context, event Event) error
}
