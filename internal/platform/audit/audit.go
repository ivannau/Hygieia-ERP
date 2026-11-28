// Package audit records who did what, to which resource, in which tenant.
package audit

import (
	"context"
	"log/slog"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
)

// Entry is one audit record.
type Entry struct {
	OccurredAt    time.Time
	Actor         string
	Action        string
	Resource      string
	ResourceID    string
	Tenant        contracts.TenantScope
	CorrelationID string
	Detail        map[string]string
}

// Recorder persists audit entries.
type Recorder interface {
	Record(ctx context.Context, entry Entry) error
}

// LogRecorder writes entries to the process log. It is a development recorder:
// production wiring must persist to the audit table so entries survive a
// restart.
type LogRecorder struct {
	Logger *slog.Logger
}

// Record writes the entry as a structured log line.
func (r *LogRecorder) Record(_ context.Context, entry Entry) error {
	attributes := []any{
		"actor", entry.Actor,
		"action", entry.Action,
		"resource", entry.Resource,
		"resource_id", entry.ResourceID,
		"company_id", entry.Tenant.CompanyID,
		"facility_id", entry.Tenant.FacilityID,
		"occurred_at", entry.OccurredAt.UTC().Format(time.RFC3339Nano),
	}
	if entry.CorrelationID != "" {
		attributes = append(attributes, "correlation_id", entry.CorrelationID)
	}
	for key, value := range entry.Detail {
		attributes = append(attributes, key, value)
	}
	r.Logger.Info("audit", attributes...)
	return nil
}
