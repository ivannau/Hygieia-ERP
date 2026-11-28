// Package outbox records domain events in the same transaction as the state
// change that produced them. Delivery is a separate, retryable step.
package outbox

import (
	"context"
	"sync"

	"github.com/ivannau/hygieia-erp/contracts"
)

// Recorder persists an event alongside the state change.
type Recorder interface {
	Record(ctx context.Context, event contracts.Event) error
}

// Memory keeps events in process memory. It is a development recorder: events
// are lost on restart, so production wiring must use the transactional table.
type Memory struct {
	mu     sync.Mutex
	events []contracts.Event
}

// NewMemory returns an empty in-memory recorder.
func NewMemory() *Memory { return &Memory{} }

// Record appends the event.
func (m *Memory) Record(_ context.Context, event contracts.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, event)
	return nil
}

// Drain returns and forgets the recorded events.
func (m *Memory) Drain() []contracts.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	drained := m.events
	m.events = nil
	return drained
}
